// Package positions keeps in Redis where the drivers are.
//
// It is only an index. It can be erased or be wrong about who is free: whether
// a driver can take a delivery is decided by busy_drivers, in Postgres.
//
// A driver leaves drivers:available when the assignment finds that they are
// busy: right after giving them a delivery, or when Postgres refuses them. Only
// their own pings put them back, once they have no delivery. Nothing else does,
// so whoever ends a delivery has nothing to do here.
package positions

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/samuka7abr/larica/internal/delivery"
)

const (
	// availableKey is a geographic index with the drivers without a delivery.
	availableKey = "drivers:available"
	// driverKey, followed by the ID of the driver, is a hash with their last
	// position: latitude, longitude and recorded_at, in Unix milliseconds.
	driverKey = "driver:"
	// driverTTL is how long a driver who stopped sending is remembered.
	driverTTL = 60 * time.Second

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
	if math.Abs(point.Latitude) > maxLatitude {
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

// Put stores the position of a free driver, without comparing it with the
// previous one. It serves the tests until task 5 of M3 brings the pings.
func (i *Index) Put(ctx context.Context, driver string, position delivery.Location, recordedAt time.Time) error {
	_, err := i.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.HSet(ctx, driverKey+driver,
			"latitude", strconv.FormatFloat(position.Latitude, 'f', -1, 64),
			"longitude", strconv.FormatFloat(position.Longitude, 'f', -1, 64),
			"recorded_at", recordedAt.UnixMilli())
		pipe.Expire(ctx, driverKey+driver, driverTTL)
		pipe.GeoAdd(ctx, availableKey, &redis.GeoLocation{Name: driver, Latitude: position.Latitude, Longitude: position.Longitude})
		return nil
	})
	if err != nil {
		return fmt.Errorf("store position: %w", err)
	}
	return nil
}
