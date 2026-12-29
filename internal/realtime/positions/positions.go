// Package positions relays the positions of the drivers, from Redis to whoever
// follows an order. Positions are never logged.
package positions

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"

	deliveryv1 "github.com/samuka7abr/larica/gen/larica/delivery/v1"
)

const (
	// prefix of the channel and of the key of an order, the contract with Delivery.
	prefix = "location:"

	commandTimeout = 2 * time.Second
	retryDelay     = time.Second
	channelSize    = 1000
)

var invalidTotal = promauto.NewCounter(prometheus.CounterOpts{
	Name: "larica_tracking_invalid_positions_total",
	Help: "Positions read from Redis and rejected.",
})

// Position is where the driver of an order was.
type Position struct {
	Latitude, Longitude float64
	RecordedAt          time.Time
	Live                bool // published just now, not read from the last one stored
}

// Hub keeps one subscription for each order that has followers. It is safe for
// concurrent use, and only Run talks to Redis: following never waits for it.
type Hub struct {
	redis *redis.Client
	wake  chan struct{}

	mu        sync.Mutex
	followers map[string]map[*Follower]struct{} // by channel
	changed   map[string]struct{}               // channels to subscribe or to leave
	reads     map[string]struct{}               // keys to read
}

// NewHub returns a hub that relays nothing until it runs.
func NewHub(client *redis.Client) *Hub {
	return &Hub{
		redis: client, wake: make(chan struct{}, 1),
		followers: map[string]map[*Follower]struct{}{},
		changed:   map[string]struct{}{}, reads: map[string]struct{}{},
	}
}

// Follower has a single slot, which a newer position overwrites.
type Follower struct {
	hub     *Hub
	channel string
	slot    chan Position
}

// Follow starts to receive the positions of an order. The follower must be closed.
func (h *Hub) Follow(order uuid.UUID) *Follower {
	follower := &Follower{hub: h, channel: prefix + order.String(), slot: make(chan Position, 1)}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.followers[follower.channel] == nil {
		h.followers[follower.channel] = map[*Follower]struct{}{}
		h.mark(h.changed, follower.channel)
	}
	h.followers[follower.channel][follower] = struct{}{}
	return follower
}

// Positions gets the newest position. It may repeat one.
func (f *Follower) Positions() <-chan Position { return f.slot }

// Refresh asks for the last stored position, which arrives at Positions.
func (f *Follower) Refresh() {
	f.hub.mu.Lock()
	defer f.hub.mu.Unlock()
	f.hub.mark(f.hub.reads, f.channel)
}

// Close stops following. The last follower of an order ends its subscription.
func (f *Follower) Close() {
	h := f.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.followers[f.channel], f)
	if len(h.followers[f.channel]) == 0 {
		delete(h.followers, f.channel)
		h.mark(h.changed, f.channel)
	}
}

// mark must be called with the lock.
func (h *Hub) mark(set map[string]struct{}, channel string) {
	set[channel] = struct{}{}
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// Run relays until ctx is done. Redis being down does not end it: the client
// reconnects and subscribes again by itself.
func (h *Hub) Run(ctx context.Context) error {
	pubsub := h.redis.Subscribe(ctx)
	defer func() { _ = pubsub.Close() }()
	incoming := pubsub.ChannelWithSubscriptions(redis.WithChannelSize(channelSize))
	go h.receive(incoming) // ends when pubsub is closed

	var retry <-chan time.Time
	failing := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.wake:
		case <-retry:
			retry = nil
		}
		err := h.apply(ctx, pubsub)
		switch {
		case err != nil && !failing:
			slog.WarnContext(ctx, "positions unavailable", "error", err)
		case err == nil && failing:
			slog.InfoContext(ctx, "positions available again")
		}
		if failing = err != nil; failing && retry == nil {
			retry = time.After(retryDelay)
		}
	}
}

// apply subscribes before it reads, so that no position is lost in between.
func (h *Hub) apply(ctx context.Context, pubsub *redis.PubSub) error {
	var subscribe, unsubscribe []string
	h.mu.Lock()
	for channel := range h.changed {
		if h.followers[channel] != nil {
			subscribe = append(subscribe, channel)
		} else {
			unsubscribe = append(unsubscribe, channel)
		}
	}
	reads := slices.Collect(maps.Keys(h.reads))
	clear(h.changed)
	clear(h.reads)
	h.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	if len(unsubscribe) > 0 {
		// An error does not matter: the client forgets the channels anyway.
		_ = pubsub.Unsubscribe(ctx, unsubscribe...)
	}
	if len(subscribe) > 0 {
		if err := pubsub.Subscribe(ctx, subscribe...); err != nil {
			h.mu.Lock()
			defer h.mu.Unlock()
			for _, channel := range subscribe {
				h.changed[channel] = struct{}{} // for the retry
			}
			return err
		}
	}
	if len(reads) == 0 {
		return nil
	}
	values, err := h.redis.MGet(ctx, reads...).Result()
	if err != nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, channel := range reads {
			h.reads[channel] = struct{}{} // for the retry
		}
		return err
	}
	for i, value := range values {
		if text, ok := value.(string); ok { // not ok when there is none
			h.deliver(reads[i], text, false)
		}
	}
	return nil
}

func (h *Hub) receive(incoming <-chan any) {
	for message := range incoming {
		switch message := message.(type) {
		case *redis.Subscription:
			// Also after a reconnection, when positions may have been lost.
			if message.Kind == "subscribe" {
				h.mu.Lock()
				h.mark(h.reads, message.Channel)
				h.mu.Unlock()
			}
		case *redis.Message:
			h.deliver(message.Channel, message.Payload, true)
		}
	}
}

// deliver never waits for a follower.
func (h *Hub) deliver(channel, payload string, live bool) {
	position, ok := decode(payload)
	if !ok {
		invalidTotal.Inc()
		return
	}
	position.Live = live
	h.mu.Lock()
	defer h.mu.Unlock()
	for follower := range h.followers[channel] {
		newest := position
		select {
		case waiting := <-follower.slot:
			if waiting.RecordedAt.After(newest.RecordedAt) {
				newest = waiting
			}
		default:
		}
		follower.slot <- newest // the only sender, and the slot is empty
	}
}

func decode(payload string) (Position, bool) {
	var message deliveryv1.OrderLocation
	if err := proto.Unmarshal([]byte(payload), &message); err != nil {
		return Position{}, false
	}
	point := message.GetLocation()
	latitude, longitude := point.GetLatitude(), point.GetLongitude()
	// Written this way to reject NaN.
	valid := latitude >= -90 && latitude <= 90 && longitude >= -180 && longitude <= 180
	if point == nil || !valid || message.GetRecordedAt().CheckValid() != nil {
		return Position{}, false
	}
	return Position{Latitude: latitude, Longitude: longitude, RecordedAt: message.GetRecordedAt().AsTime()}, true
}
