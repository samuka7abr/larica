package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/samuka7abr/larica/internal/realtime"
	"github.com/samuka7abr/larica/internal/realtime/positions"
)

var errSlow = errors.New("client is too slow")

// stream writes server-sent events, each with its own deadline.
type stream struct {
	stop    context.Context // of the service
	w       io.Writer
	control *http.ResponseController
	timeout time.Duration
}

// interrupt makes a write in progress fail.
func (s *stream) interrupt() { _ = s.control.SetWriteDeadline(time.Now()) }

func (s *stream) write(text string) error {
	if err := s.control.SetWriteDeadline(time.Now().Add(s.timeout)); err != nil {
		return fmt.Errorf("set write deadline: %w", err)
	}
	if err := s.stop.Err(); err != nil {
		return err // the line above may have undone interrupt
	}
	if _, err := io.WriteString(s.w, text); err != nil {
		return fmt.Errorf("write event: %w", err)
	}
	if err := s.control.Flush(); err != nil {
		return fmt.Errorf("write event: %w", err)
	}
	return nil
}

type pointData struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type statusData struct {
	Status       string     `json:"status"`
	CancelReason string     `json:"cancel_reason,omitempty"`
	Pickup       *pointData `json:"pickup,omitempty"`
	Dropoff      *pointData `json:"dropoff,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type locationData struct {
	pointData
	RecordedAt time.Time `json:"recorded_at"`
}

// locationEvent has no ID: a position is not a state that a client resumes from.
func locationEvent(position positions.Position) string {
	var events strings.Builder
	writeEvent(&events, "location", "", locationData{
		pointData:  pointData{Latitude: position.Latitude, Longitude: position.Longitude},
		RecordedAt: position.RecordedAt,
	})
	return events.String()
}

// progress orders the statuses: a transition never goes back in it.
var progress = map[realtime.Status]int{
	"pending_payment": 1, "awaiting_restaurant": 2, "preparing": 3, "driver_assigned": 4,
	realtime.StatusPickedUp: 5, realtime.StatusDelivered: 6, "refunding": 7, realtime.StatusCancelled: 8,
}

// parseEventID returns the state of a client that sends Last-Event-ID. An
// unknown value gives the state of a new client.
func parseEventID(id string) realtime.State {
	name, suffix, found := strings.Cut(id, "+")
	state := realtime.State{Status: realtime.Status(name), Nearby: found}
	if progress[state.Status] == 0 || found && (suffix != "nearby" || state.Status != realtime.StatusPickedUp) {
		return realtime.State{}
	}
	return state
}

// behind reports whether the state is older than what the client has.
func behind(state, sent realtime.State) bool {
	known := progress[state.Status]
	return known != 0 && known < progress[sent.Status]
}

// difference returns the events that take a client from one state to another.
// Their ID is the state that the client reaches with them.
func difference(from, to realtime.State) string {
	var events strings.Builder
	if from.Status != to.Status {
		data := statusData{Status: string(to.Status), CancelReason: to.CancelReason, UpdatedAt: to.UpdatedAt}
		if to.Route != nil {
			pickup, dropoff := pointData(to.Route.Pickup), pointData(to.Route.Dropoff)
			data.Pickup, data.Dropoff = &pickup, &dropoff
		}
		writeEvent(&events, "status", string(to.Status), data)
	}
	if to.Nearby && !from.Nearby {
		writeEvent(&events, "nearby", string(to.Status)+"+nearby", struct{}{})
	}
	return events.String()
}

func writeEvent(events *strings.Builder, name, id string, data any) {
	encoded, _ := json.Marshal(data) // only structs of this file
	fmt.Fprintf(events, "event: %s\n", name)
	if id != "" {
		fmt.Fprintf(events, "id: %s\n", id)
	}
	fmt.Fprintf(events, "data: %s\n\n", encoded)
}
