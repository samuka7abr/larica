// Package positions keeps in Redis where the drivers are.
//
// It is only an index. It can be erased or be wrong about who is free: whether
// a driver can take a delivery is decided by busy_drivers, in Postgres.
//
// A driver leaves drivers:available when the assignment finds that they are
// busy: right after giving them a delivery, or when Postgres refuses them. Only
// their own pings put them back, once they have no delivery. Nothing else does,
// so whoever ends a delivery has nothing to do here.
//
// The position of a driver who is carrying an order is also published for the
// real-time gateway. It never goes to Kafka or to a log.
package positions

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/samuka7abr/larica/gen/larica/common/v1"
	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
	"github.com/samuka7abr/larica/internal/delivery"
)

const (
	// availableKey is a geographic index with the drivers without a delivery.
	availableKey = "drivers:available"
	// driverKey, followed by the ID of the driver, is a hash with their last
	// position: latitude, longitude and recorded_at, in Unix milliseconds.
	driverKey = "driver:"
	// locationKey, followed by the ID of an order, has the last OrderLocation.
	// The channel of the same name has all of them.
	locationKey = "location:"
	// positionTTL is how long a driver who stopped sending is remembered.
	positionTTL = 60 * time.Second

	searchRadius = 10_000 // meters
	searchLimit  = 20
	freshness    = 15 * time.Second
	// maxLatitude is the limit of the geographic commands of Redis.
	maxLatitude = 85.05112878
)

// searchScript returns the number of members removed for having no position,
// followed by the drivers whose position is recent enough, nearest first. It is
// a script so that a ping cannot arrive between the check and the removal.
var searchScript = redis.NewScript(`
local result = {0}
local members = redis.call('GEOSEARCH', KEYS[1], 'FROMLONLAT', ARGV[1], ARGV[2],
	'BYRADIUS', ARGV[3], 'm', 'ASC', 'COUNT', ARGV[4])
for _, id in ipairs(members) do
	local recorded_at = redis.call('HGET', ARGV[5] .. id, 'recorded_at')
	if not recorded_at then
		redis.call('ZREM', KEYS[1], id)
		result[1] = result[1] + 1
	elseif tonumber(recorded_at) >= tonumber(ARGV[6]) then
		result[#result + 1] = id
	end
end
result[1] = tostring(result[1])
return result
`)

// Index finds drivers by position.
type Index struct{ client *redis.Client }

// NewIndex does not check that Redis answers.
func NewIndex(client *redis.Client) *Index { return &Index{client: client} }

// Nearest returns the drivers around a point that seem to be free, nearest
// first.
func (i *Index) Nearest(ctx context.Context, point delivery.Location, now time.Time) ([]string, error) {
	if !Supports(point) {
		return nil, nil // no driver can be indexed there
	}
	for {
		result, err := searchScript.Run(ctx, i.client, []string{availableKey},
			point.Longitude, point.Latitude, searchRadius, searchLimit, driverKey, now.Add(-freshness).UnixMilli()).StringSlice()
		if err != nil {
			return nil, fmt.Errorf("search drivers: %w", err)
		}
		// Drivers who went home may hide the ones behind them, so look again
		// now that they are gone.
		if removed, drivers := result[0], result[1:]; removed == "0" || len(drivers) > 0 {
			return drivers, nil
		}
	}
}

// Remove takes busy drivers out of the search.
func (i *Index) Remove(ctx context.Context, drivers ...string) error {
	members := make([]any, len(drivers))
	for n, driver := range drivers {
		members[n] = driver
	}
	if err := i.client.ZRem(ctx, availableKey, members...).Err(); err != nil {
		return fmt.Errorf("remove drivers: %w", err)
	}
	return nil
}

// Supports is false for places that Redis cannot index. Nobody delivers there.
func Supports(location delivery.Location) bool {
	return location.Valid() && math.Abs(location.Latitude) <= maxLatitude
}

// storeScript writes a position, unless the last one is not the one that the
// caller expects, or is not older. In that case it returns the last one.
var storeScript = redis.NewScript(`
local last = redis.call('HMGET', KEYS[1], 'recorded_at', 'latitude', 'longitude')
if last[1] and (last[1] ~= ARGV[1] or tonumber(last[1]) >= tonumber(ARGV[2])) then
	return last
end
redis.call('HSET', KEYS[1], 'recorded_at', ARGV[2], 'latitude', ARGV[3], 'longitude', ARGV[4])
redis.call('PEXPIRE', KEYS[1], ARGV[5])
if ARGV[6] ~= '' then
	redis.call('GEOADD', KEYS[2], ARGV[4], ARGV[3], ARGV[6])
end
if ARGV[7] ~= '' then
	redis.call('SET', KEYS[3], ARGV[7], 'PX', ARGV[5])
	redis.call('PUBLISH', KEYS[3], ARGV[7])
end
return {}
`)

// Update is a new position of a driver.
type Update struct {
	DriverID string
	// Last is the position that Position was compared with, or zero.
	Last, Position delivery.Position
	// Available drivers can be found by the search.
	Available bool
	// OrderID is the order that the driver is carrying, whose customer sees the
	// position. It is uuid.Nil if there is none.
	OrderID uuid.UUID
}

// Store returns the position that is now the last one of the driver. If it is
// not the one of the update, another connection of the same driver was faster:
// nothing was written, and the update has to be compared with that one.
func (i *Index) Store(ctx context.Context, update Update) (delivery.Position, error) {
	last, member, order, payload := "", "", "", []byte{}
	if !update.Last.RecordedAt.IsZero() {
		last = milliseconds(update.Last)
	}
	if update.Available {
		member = update.DriverID
	}
	if update.OrderID != uuid.Nil {
		var err error
		if payload, err = encode(update.Position); err != nil {
			return delivery.Position{}, err
		}
		order = update.OrderID.String()
	}
	stored, err := storeScript.Run(ctx, i.client, []string{driverKey + update.DriverID, availableKey, locationKey + order},
		last, milliseconds(update.Position), degrees(update.Position.Location.Latitude), degrees(update.Position.Location.Longitude),
		positionTTL.Milliseconds(), member, payload).StringSlice()
	if err != nil {
		return delivery.Position{}, fmt.Errorf("store position: %w", err)
	}
	if len(stored) == 0 {
		return update.Position, nil
	}
	return decode(stored)
}

func milliseconds(position delivery.Position) string {
	return strconv.FormatInt(position.RecordedAt.UnixMilli(), 10)
}

func degrees(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

func encode(position delivery.Position) ([]byte, error) {
	payload, err := proto.Marshal(&deliveryv1.OrderLocation{
		Location:   &commonv1.GeoPoint{Latitude: position.Location.Latitude, Longitude: position.Location.Longitude},
		RecordedAt: timestamppb.New(position.RecordedAt),
	})
	if err != nil {
		return nil, fmt.Errorf("encode position: %w", err)
	}
	return payload, nil
}

func decode(stored []string) (delivery.Position, error) {
	// The errors of strconv show the value, and no position can go to a log.
	invalid := errors.New("stored position is invalid")
	if len(stored) != 3 {
		return delivery.Position{}, invalid
	}
	recordedAt, timeErr := strconv.ParseInt(stored[0], 10, 64)
	latitude, latitudeErr := strconv.ParseFloat(stored[1], 64)
	longitude, longitudeErr := strconv.ParseFloat(stored[2], 64)
	if timeErr != nil || latitudeErr != nil || longitudeErr != nil {
		return delivery.Position{}, invalid
	}
	return delivery.Position{
		Location:   delivery.Location{Latitude: latitude, Longitude: longitude},
		RecordedAt: time.UnixMilli(recordedAt).UTC(),
	}, nil
}
