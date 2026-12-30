# PRD: larica, a food delivery platform

December 27, 2026 · @Samuel

## Summary

A food delivery platform in Go with event-driven microservices: restaurants publish menus, customers order, and drivers deliver with live location.

The product is the pretext. The goal is a portfolio project that shows software architecture decisions working under load and under failure.

This repository holds only the software. Infrastructure (Kubernetes, GitOps and cloud) stays outside it.

## Goals and scope

The project succeeded if an outsider opens the repository, understands the decisions and can watch the system recover from a failure.

| Goal | How to measure it |
| --- | --- |
| Show event-driven architecture | Full saga with compensation, covered by an end-to-end test |
| Record decisions | One ADR per relevant decision, with the rejected alternatives |
| Hold up an interview conversation | Load report and the postmortem of a chaos test |

**Out of scope**

- Real payments: Payment uses a simulated provider with configurable failures
- Native mobile apps: the demo is a web page with a map
- Coupons, ratings, chat, restaurant payouts and in-house routing
- Production infrastructure: cluster, GitOps and cloud
- Event sourcing: each service's Postgres holds the current state, and Kafka carries the facts

## Users and main flow

| Profile | What they need to do |
| --- | --- |
| Customer | See the menu, order, pay and follow the status and the driver on the map |
| Restaurant | Keep the menu and accept or reject orders |
| Driver | Get a delivery, send location, confirm pickup and drop-off |
| Technical reviewer | Start the system with one command, read the decisions and see traces and metrics |

The reviewer is the real audience of the repository.

1. The customer sends the order and gets `202 Accepted` with status `pending_payment`.
2. The payment is approved and the restaurant receives the order.
3. The restaurant accepts and the system looks for the nearest available driver.
4. The driver confirms pickup and the customer starts seeing their position on the map.
5. At 200 m from the destination, the customer gets a single notice that the order is arriving.
6. The driver confirms the delivery and the saga ends.

## Functional requirements

Six Go services. The menu lives inside Restaurant, since splitting them would only add a network call.

### Order

- **ORD-1:** create an order with an idempotency key sent by the customer
- **ORD-2:** store the name and price of each item at the time of purchase, in cents (`int64`)
- **ORD-3:** orchestrate the saga and reject invalid status transitions
- **ORD-4:** expire steps with no answer and start the compensation
- **ORD-5:** allow the customer to cancel until the restaurant accepts

### Payment

- **PAY-1:** approve or decline the charge through a simulated provider
- **PAY-2:** guarantee at most one charge and one refund per order
- **PAY-3:** refund an approved payment once the order is already cancelled

### Restaurant

- **RES-1:** register restaurants and items, with availability per item
- **RES-2:** list restaurants and menus over HTTP
- **RES-3:** accept or reject orders
- **RES-4:** report current price and availability when an order is created

### Delivery

- **DEL-1:** assign the nearest available driver, never the same one to two orders
- **DEL-2:** receive location over gRPC streaming, every 3 to 5 s, and drop out-of-order or impossible pings
- **DEL-3:** store the last position in Redis with a TTL and publish the update
- **DEL-4:** emit `delivery.driver_nearby` exactly once on entering the 200 m radius
- **DEL-5:** record pickup and drop-off

### Real-time gateway

- **RTG-1:** send status and location to the customer over SSE
- **RTG-2:** send the last known position as soon as the customer connects
- **RTG-3:** let only the order's owner in, with location visible only between pickup and drop-off
- **RTG-4:** drop old positions for slow clients without stalling the others

### Notification

- **NOT-1:** consume status changes and `delivery.driver_nearby`
- **NOT-2:** record the notice in a log or test email, without repeating a message

### Driver simulator

- **SIM-1:** move N drivers along real OSRM routes, for the demo and load tests

## Saga

Order orchestrates the saga: it publishes the next command, waits for the answer and is the only one that changes the order's status.

```mermaid
stateDiagram-v2
    [*] --> pending_payment
    pending_payment --> awaiting_restaurant: payment approved
    awaiting_restaurant --> preparing: restaurant accepts
    preparing --> driver_assigned: driver assigned
    driver_assigned --> picked_up: pickup confirmed
    picked_up --> delivered: delivery confirmed
    pending_payment --> cancelled: decline, deadline or cancellation
    awaiting_restaurant --> refunding: rejection, deadline or cancellation
    preparing --> refunding: no driver after retries
    refunding --> cancelled: refund done
    delivered --> [*]
    cancelled --> [*]
```

If an approval arrives after the cancellation, Order asks for a refund and the order stays `cancelled`.

Each topic has a single producer and uses `order_id` as the key, which keeps the events of an order in sequence. Location does not go through Kafka: each position replaces the previous one, so losing one has no effect.

## Non-functional requirements

| Requirement | Target | How to prove it |
| --- | --- | --- |
| Latency to create an order | p95 below 300 ms | k6 |
| Latency of a driver ping to the customer | p99 below 1 s | Simulator + Prometheus |
| Concurrent drivers | 5,000 | Simulator |
| Duplicate charges | Zero | Test that redelivers messages |
| Recovery with Payment down for 60 s | No order stuck after 5 min | Chaos test |

- **Reliability:** each service writes the change and the event in one transaction (outbox); every consumer is idempotent; messages that keep failing go to a DLQ without stalling the partition.
- **Observability:** one OpenTelemetry trace follows the order through every service, Kafka included; Grafana shows consumer lag, saga duration, compensation rate and DLQ messages.
- **Security:** no plain-text secrets in Git; each service has its own database user; CI blocks incompatible contract changes and images with a critical vulnerability.
