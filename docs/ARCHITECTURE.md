# Architecture

How the system works today. The reasons behind each choice are in [DECISIONS](DECISIONS.md), and what the product has to do is in the [PRD](PRD.md).

## Services

| Service | Responsibility | Comes in through | Data |
| --- | --- | --- | --- |
| `order` | Saga, order status, deadlines and compensation | HTTP `:8080`; topics `payments`, `restaurants`, `deliveries` | database `order` |
| `payment` | At most one charge and one refund per order, on a simulated provider | topic `orders` | database `payment` |
| `restaurant` | Menu, price quote and the answer to each order | HTTP `:8081`, gRPC `:9090`, topic `orders` | database `restaurant` |
| `delivery` | Assigns the nearest driver, takes positions, pickup and drop-off | gRPC `:9090`, topic `orders` | database `delivery`, Redis |
| `notification` | One notice of each kind per order, on a simulated provider (a log) | topics `orders`, `deliveries` | database `notification` |
| `realtime` | Status and position over SSE, and the customer page | HTTP `:8082`; topics `orders`, `deliveries` | memory, Redis |
| `simulator` | Drivers that move along recorded routes | gRPC client of `delivery` | none |

Every process serves `/metrics`, `/healthz` and `/readyz` on a port of its own (`METRICS_ADDR`, `:9100`). Liveness and readiness do not check Postgres or Kafka.

Shared code is in `internal/platform/`: outbox, consumer, groupless reader, clients for Postgres, Kafka, Redis and gRPC, JWT, telemetry, CORS and the process life cycle. Each service is split into `domain/`, `app/` and `adapters/` (see [AGENTS.md](../AGENTS.md)).

## Saga

The state diagram is in the [PRD](PRD.md#saga), and a test checks the whole transition matrix.

| Topic | Producer | Consumers |
| --- | --- | --- |
| `orders` | `order` | `payment`, `restaurant`, `delivery`, `notification`, `realtime` |
| `payments` | `payment` | `order` |
| `restaurants` | `restaurant` | `order` |
| `deliveries` | `delivery` | `order`, `notification`, `realtime` |

The key is always the `order_id`. The DLQ of a group is named `<topic>.<service>.dlq`. Topics are created from [`compose/kafka/topics.txt`](../compose/kafka/topics.txt).

Contracts are in [`proto/`](../proto/), and CI rejects incompatible changes. Every event carries `event_id`, `type`, `version`, `occurred_at`, `order_id` and the trace context.

A consumer applies up to 4 orders of one partition at a time. Events of one order stay in order, and the offset only advances over what finished with no gap.

## Limits and pools

| Setting | Value |
| --- | --- |
| Orders per customer (`ORDER_RATE_LIMIT`) | 5 per second after a burst of 30, per instance; above that, `429` |
| Database pool, at least | `order` 24, `restaurant` 16, `payment`, `delivery` and `notification` 12; `pool_max_conns` in the URL wins |
| Postgres in Compose | `max_connections=200`, since the pools together can pass 100 |

## Deadlines

| Status | What keeps the order moving |
| --- | --- |
| `pending_payment` | `PAYMENT_TIMEOUT` (2 min) in Order |
| `awaiting_restaurant` | `RESTAURANT_TIMEOUT` (5 min) in Order |
| `preparing` | `DRIVER_SEARCH_TIMEOUT` (2 min) in Delivery. With Delivery down, `DELIVERY_TIMEOUT` (10 min) in Order |
| `driver_assigned` | `PICKUP_TIMEOUT` (15 min): Delivery swaps the driver. The status does not go back |
| `picked_up` | Nothing: the driver has the food |
| `refunding` | The command stays in Kafka until Payment is back |

`larica_order_oldest_seconds{status}` shows the age of the oldest order in each non-final status.

## Races

| Situation | Who decides |
| --- | --- |
| Driver assigned as Order expires it | The lock on the order row. If the deadline passed, Order ignores the assignment, and Delivery cancels on reading `REFUNDING` |
| Pickup while the delivery is cancelled or reassigned | The lock on the delivery row. The loser gets `FAILED_PRECONDITION` |
| Restaurant accepts right at the deadline | If Order already sees it as late, it ignores it and refunds |
| Cancellation before the restaurant reads the order | The accept goes out, Order ignores it, and the pending approval becomes `cancelled` |
| Restaurant down | No order is created (`503`). Paid ones wait in Kafka until their deadline |

## Delivery

The truth is in Delivery's Postgres, and Redis is only a position index.

- `deliveries`: one row per order, `searching`, `assigned`, `picked_up`, `completed`, `failed` or `cancelled`.
- `busy_drivers`: `driver_id` is the key. To assign is to insert here in the transaction that changes the delivery and writes the event.
- The search loop reserves a delivery with `FOR UPDATE SKIP LOCKED`, drops the transaction, asks Redis for the nearest drivers and opens another transaction to assign.

| Redis key | Content |
| --- | --- |
| `driver:{driver_id}` | Last position, TTL of 60 s |
| `drivers:available` | Geo index of free drivers |
| `location:{order_id}` | Position between pickup and drop-off, also published on the channel of the same name |

A ping that is out of order, more than 5 s ahead, more than 30 s late or above `MAX_DRIVER_SPEED_KMH` is dropped and counted. Under 200 m from the destination a single `delivery.driver_nearby` goes out. The server closes connections older than 5 minutes, to spread them again.

## Restaurant

| Call | Who can |
| --- | --- |
| `GET /restaurants`, `GET /restaurants/{id}/menu` | Public |
| `PUT /restaurants/{id}`, `PUT /restaurants/{id}/items/{item_id}` | Restaurant token whose `subject` is `{id}` |
| `GET /restaurants/{id}/orders?status=pending` | Same |
| `POST /restaurants/{id}/orders/{order_id}/accept` and `/reject` | Same |

`approvals` has one row per order. To decide is to lock the row, change the status and write the event to the outbox. The automatic answer (`RESTAURANT_AUTO_ANSWER`, on in Compose) uses the same use case as HTTP.

## Notices

| Source | Notice |
| --- | --- |
| `awaiting_restaurant` | Payment approved |
| `preparing` | Restaurant accepted |
| `driver_assigned` | Driver on the way to the restaurant |
| `picked_up` | Order out for delivery |
| `delivery.driver_nearby` | Order arriving |
| `delivered` | Order delivered |
| `refunding` | Cancelled, refund in progress |
| `cancelled` | Refund done, or order cancelled |

The consumer only writes the notice, and sending runs outside it. Events older than `NOTIFICATION_MAX_AGE` (1 h) produce no notice.

## Real time

`GET /tracking/orders/{id}`, with the token of the customer who owns the order. Someone else's order and a missing order get the same `404`.

| SSE event | `id` | Data |
| --- | --- | --- |
| `status` | The status, such as `picked_up` or `picked_up+nearby` | `status`, `cancel_reason`, `pickup`, `dropoff`, `updated_at` |
| `nearby` | `picked_up+nearby` | `{}` |
| `location` | None | `latitude`, `longitude`, `recorded_at` |

On reconnect, the gateway compares `Last-Event-ID` with what it knows and sends the difference. A comment every 15 s keeps the connection open. Each client has a short status queue and one position slot, which the newest overwrites. A client that does not read for 10 s is dropped. Positions only go out between pickup and drop-off.

The page is at `/tracking/`, with no framework: HTML, CSS and JavaScript served by `realtime`, with Leaflet and the fonts vendored. The link is `/tracking/#order=<id>&token=<jwt>`, or just `#token=<jwt>` to open the menu. What follows `#` never reaches the server. The page calls Order and Restaurant straight from the browser, allowed by `WEB_ORIGIN`.

## Verification under failure

`cmd/invariants` reads the databases and Kafka and reports what was broken. Chaos (`make chaos`) and load (`make load`) use it.

| Invariant | How it is checked |
| --- | --- |
| No order lost | Every accepted order ends `delivered` or `cancelled` |
| No duplicate charge | One approved charge per order at the provider |
| One refund only | `cancelled` with a charge has one; `delivered` has none |
| One arrival notice only | At most one `delivery.driver_nearby` `event_id` per order |
| Nothing stuck | Outbox with nothing pending and empty DLQ |

Chaos injects one failure per test, using only `docker compose` and `docker network`: killed service, Kafka, Postgres, Redis or Payment down, network cut, unstable provider and repeated events.

Results are in the [load report](LOAD.md) and the [postmortem](POSTMORTEM.md). CI runs the e2e tests. Chaos and full load are run by hand.

## Known limits

- `picked_up` has no automatic way out, and `driver_assigned` only moves if a driver shows up.
- One broker and one Postgres in Compose: the tests prove recovery, not high availability.
- A hung process that keeps its connection holds the advisory lock, and that service's outbox stops.
- The DLQ has no replay.
- `orders`, `payments`, `deliveries`, `approvals` and `notifications` grow with no archiving.
- Tracking an order older than 24 hours returns `404`.
- The price seen on the page can change before the order. The response has the total charged.
- There is no way to delete an item or close a restaurant: the item is marked unavailable.
- The simulator uses the JWT secret to issue its own tokens.
- The OpenStreetMap tile usage policy must be checked before a public demo.
- The ping p99 does not include the client's network, and nothing has been measured on a dedicated server.
