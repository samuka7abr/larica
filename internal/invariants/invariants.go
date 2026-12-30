// Package invariants judges, after a failure or a load test, what must still be
// true of the whole system (docs/ARCHITECTURE.md). It is a test tool, not a service: it
// reads the databases of Order and Payment and the topics of Kafka, and changes
// nothing in any of them.
//
// It knows the tables and topics of the services by name, because it imports
// none of them.
package invariants

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	attemptTimeout = time.Minute
	interval       = 2 * time.Second
)

// Options chooses what to check.
type Options struct {
	// Since is when the test started. Orders created and messages sent before
	// it are not judged, but no event may be waiting in an outbox.
	Since time.Time
	// Accepted has the orders that the API accepted. They must all exist.
	Accepted []uuid.UUID
	// RequireNearby asks for one arrival notice for each delivered order, which
	// only holds if nothing interrupted the positions of the drivers.
	RequireNearby bool
}

// Violation is one thing that does not hold.
type Violation struct {
	// OrderID is "-" when the problem cannot be traced to an order.
	OrderID string
	Problem string
}

func (v Violation) String() string { return v.OrderID + ": " + v.Problem }

// Report is the result of one look at the system.
type Report struct {
	// Orders is how many were judged.
	Orders     int
	Violations []Violation
}

func (r *Report) add(orderID, format string, arguments ...any) {
	// Only an ID is printed: a key that is something else could be anything.
	if _, err := uuid.Parse(orderID); err != nil {
		orderID = "-"
	}
	r.Violations = append(r.Violations, Violation{orderID, fmt.Sprintf(format, arguments...)})
}

// Checker looks at the system.
type Checker struct {
	orders, payments *pgxpool.Pool
	brokers          string
	// Retrying, if set, is called by Wait before looking again.
	Retrying func(Report, error)
}

// New takes the databases of Order and Payment and the list of brokers.
func New(orders, payments *pgxpool.Pool, brokers string) *Checker {
	return &Checker{orders: orders, payments: payments, brokers: brokers}
}

// Wait looks until everything holds or the time is over, and returns the last
// result. An error means that the last look could not be completed. Without
// time to wait, it looks once.
func (c *Checker) Wait(ctx context.Context, options Options, wait time.Duration) (Report, error) {
	deadline, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		// The deadline does not cut a look in half: it only stops the next one.
		report, err := c.Check(ctx, options)
		if err == nil && len(report.Violations) == 0 || deadline.Err() != nil {
			return report, err
		}
		if c.Retrying != nil {
			c.Retrying(report, err)
		}
		select {
		case <-deadline.Done():
			return report, err
		case <-time.After(interval):
		}
	}
}

// Check looks once. An error means that it could not look.
func (c *Checker) Check(ctx context.Context, options Options) (Report, error) {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	var report Report

	orders, err := c.readOrders(ctx, &report, options)
	if err != nil {
		return Report{}, fmt.Errorf("read order database: %w", err)
	}
	report.Orders = len(orders)
	money, err := c.readPayments(ctx, &report, orders)
	if err != nil {
		return Report{}, fmt.Errorf("read payment database: %w", err)
	}
	nearby, err := c.readTopics(ctx, &report, options.Since)
	if err != nil {
		return Report{}, fmt.Errorf("read kafka: %w", err)
	}

	for _, id := range options.Accepted {
		if _, ok := orders[id.String()]; !ok {
			report.add(id.String(), "accepted but missing from Order")
		}
	}
	for id, status := range orders {
		judge(&report, id, status, money[id])
		notices := len(nearby[id])
		switch {
		case notices > 1:
			report.add(id, "%d different delivery.driver_nearby events", notices)
		case notices == 0 && options.RequireNearby && status == "delivered":
			report.add(id, "delivered without delivery.driver_nearby")
		}
	}
	slices.SortFunc(report.Violations, func(a, b Violation) int {
		return cmp.Or(strings.Compare(a.OrderID, b.OrderID), strings.Compare(a.Problem, b.Problem))
	})
	return report, nil
}

// money is what the provider did for an order, and if Payment knows about it.
type money struct {
	known            bool
	charges, refunds int
}

func judge(report *Report, id, status string, m money) {
	if m.charges > 1 {
		report.add(id, "charged %d times", m.charges)
	}
	if m.refunds > 1 {
		report.add(id, "refunded %d times", m.refunds)
	}
	switch status {
	case "delivered":
		if m.charges == 0 {
			report.add(id, "delivered without a charge")
		}
		if m.refunds > 0 {
			report.add(id, "delivered and refunded")
		}
	case "cancelled":
		switch {
		case m.charges > 0 && m.refunds == 0:
			report.add(id, "cancelled and charged, without a refund")
		case m.charges == 0 && m.refunds > 0:
			report.add(id, "refunded without a charge")
		}
	default:
		report.add(id, "still %s, neither delivered nor cancelled", status)
		return
	}
	// Order asks for the charge when it creates the order. Until Payment has
	// read that, an order can look cancelled for free and be charged later.
	if !m.known {
		report.add(id, "Payment has not processed the order")
	}
}
