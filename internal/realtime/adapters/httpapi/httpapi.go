// Package httpapi streams the state of an order to its customer.
package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/samuka7abr/larica/internal/platform/auth"
	"github.com/samuka7abr/larica/internal/realtime/app"
	"github.com/samuka7abr/larica/internal/realtime/domain"
)

var clientsGauge = promauto.NewGauge(prometheus.GaugeOpts{
	Name: "larica_tracking_clients",
	Help: "Customers connected to this instance.",
})

var locationLatency = promauto.NewHistogram(prometheus.HistogramOpts{
	Name:    "larica_location_latency_seconds",
	Help:    "Time from the recording of a position to its delivery to a customer.",
	Buckets: []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
})

// Verifier returns the customer of a valid token.
type Verifier interface {
	Session(token string) (auth.Session, error)
}

// Follower receives the positions of the driver of one order, until it is closed.
type Follower interface {
	// Positions gets the newest position. It may repeat one.
	Positions() <-chan domain.Position
	// Refresh asks for the last stored position, which arrives at Positions.
	Refresh()
	Close()
}

// Follow starts to follow the positions of an order. It must not block.
type Follow func(order uuid.UUID) Follower

// Timing of the streams.
type Timing struct {
	KeepAlive    time.Duration // between comments that keep the connection open
	WriteTimeout time.Duration // for a client that does not read
}

// DefaultTiming is the one of the contract in docs/ARQUITETURA.md.
var DefaultTiming = Timing{KeepAlive: 15 * time.Second, WriteTimeout: 10 * time.Second}

type api struct {
	stop   context.Context // of the service, not of a request
	orders *app.Orders
	follow Follow
	tokens Verifier
	now    func() time.Time
	timing Timing
}

// Option adds to what New serves.
type Option func(*http.ServeMux)

// WithPage serves the tracking page, made by Page.
func WithPage(page http.Handler) Option {
	return func(mux *http.ServeMux) { mux.Handle("GET /tracking/", page) }
}

// New returns the routes of the service. Every stream ends when stop is done.
func New(stop context.Context, orders *app.Orders, follow Follow, tokens Verifier, now func() time.Time, timing Timing, options ...Option) http.Handler {
	api := &api{stop: stop, orders: orders, follow: follow, tokens: tokens, now: now, timing: timing}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /tracking/orders/{id}", api.track)
	for _, option := range options {
		option(mux)
	}
	return mux
}

func (a *api) track(w http.ResponseWriter, r *http.Request) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	session, err := a.tokens.Session(token)
	if err != nil || !strings.EqualFold(scheme, "Bearer") {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "unauthorized", "a valid bearer token is required")
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "order not found")
		return
	}
	watch, err := a.orders.Watch(session.Subject, id)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "order not found")
		return
	}
	defer watch.Close()
	follower := a.follow(id)
	defer follower.Close()

	stream := &stream{stop: a.stop, w: w, control: http.NewResponseController(w), timeout: a.timing.WriteTimeout}
	// Whoever does not read must not hold the shutdown.
	defer context.AfterFunc(a.stop, stream.interrupt)() //nolint:contextcheck // it waits for the service, not for the request
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	clientsGauge.Inc()
	defer clientsGauge.Dec()
	progress := &domain.Progress{Told: parseEventID(r.Header.Get("Last-Event-ID"))}
	if err := a.relay(r.Context(), stream, watch, follower, progress, session.ExpiresAt); err != nil {
		slog.InfoContext(r.Context(), "client dropped", "order_id", id, "error", err)
	}
}

// relay returns nil when the stream has a reason to end: the order, the token
// or the service did, or the client left.
func (a *api) relay(ctx context.Context, stream *stream, watch *app.Watch, follower Follower,
	progress *domain.Progress, until time.Time,
) error {
	expired := time.NewTimer(until.Sub(a.now()))
	defer expired.Stop()
	keepAlive := time.NewTicker(a.timing.KeepAlive)
	defer keepAlive.Stop()

	tracking := false
	for {
		var err error
		select {
		case <-ctx.Done():
			return nil
		case <-a.stop.Done():
			return nil
		case <-expired.C:
			return nil
		case <-keepAlive.C:
			err = stream.write(": keep-alive\n\n")
		case state, ok := <-watch.States():
			if !ok {
				return errSlow
			}
			// With nothing new, the empty write still sends the headers.
			from, to := progress.Advance(state)
			err = stream.write(difference(from, to))
			if to.Final() {
				return err
			}
			if on := progress.Tracking(); on != tracking {
				if tracking = on; tracking {
					follower.Refresh()
				}
			}
		case position := <-follower.Positions():
			// A status that is already waiting goes first: it may be the end of
			// the delivery, after which there is no position to tell. Another
			// ping is on its way anyway.
			if len(watch.States()) > 0 || !progress.News(position) {
				continue
			}
			if err = stream.write(locationEvent(position)); err == nil && position.Live {
				// The clock of the driver may be ahead.
				locationLatency.Observe(max(0, a.now().Sub(position.RecordedAt).Seconds()))
			}
		}
		if err != nil {
			return err
		}
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	body := map[string]any{"error": map[string]string{"code": code, "message": message}}
	_ = json.NewEncoder(w).Encode(body) // the client is gone, nothing to do
}
