# Decisions

Why the system is the way it is. [Architecture decisions](#architecture-decisions) come first, then the [log](#log) of smaller choices.

A change that alters the architecture gets a new record with the next number, using these fields: **context** (the problem and what limits the choice), **decision**, **rejected** alternatives and **consequences** (better, worse, and what would change our mind). Do not invent reasons that did not exist. A replaced record is kept and marked as superseded.

The records below were written on 2026-12-29 from the PRD, the plans and the PR descriptions. Each date is the date of the decision, and all are accepted. The milestone plans (M1 to M5) are in the [history](https://github.com/samuka7abr/larica/tree/de257995fcc32956ac8d103236bd62dfd15f1ae5/docs).

## Architecture decisions

### 0001: Saga orchestrated by Order

2026-12-27

- **Context:** an order goes through payment, restaurant and delivery, each in its own service. Any step can refuse, stall or fail, and money already charged has to come back.
- **Decision:** Order orchestrates the saga. It publishes the next command, waits for the answer and is the only one that changes the status, through the state machine, with the order row locked in the transaction.
- **Rejected:** choreography, each service reacting to the previous event, because the PRD wants a single owner of the order status. No deeper comparison was recorded.
- **Consequences:** flow, deadlines and compensation live in one place, and an invalid transition is refused. In exchange, Order knows every step: a new step changes Order.

### 0002: Kafka, keyed by `order_id`, one producer per topic

2026-12-27

- **Context:** services exchange facts asynchronously. Events of one order must arrive in sequence, and a consumer must be able to reread.
- **Decision:** events go through Kafka with Protobuf contracts. The key is always `order_id`, and each topic has one producer.
- **Rejected:** NATS or SQS. The PRD picks Kafka for replay and per-order ordering.
- **Consequences:** ordering comes from the partition, and the real-time gateway rebuilds its state by reading the topics (0010). Topics have 3 partitions, so more than 3 replicas of a consumer do not help. Topics must be created up front: auto-creation is off.

### 0003: Outbox with a relay in Go

2026-12-28

- **Context:** writing to the database and publishing to Kafka are two operations. If one fails, state and event diverge.
- **Decision:** the event goes into an `outbox` table in the same transaction as the change. A Go relay publishes in write order, one active instance per service (advisory lock), and marks a row only after the ack. It wakes after a commit and also polls every 100 ms.
- **Rejected:** Debezium, one more component to operate; `LISTEN/NOTIFY` to wake the relay, which would still need the periodic query as a guarantee.
- **Consequences:** nothing is lost while Kafka is down. An event can go out twice, hence 0004. A hung process that keeps its connection holds the lock, and that service's outbox stops.

### 0004: Idempotent consumer and failure handling

2026-12-28

- **Context:** delivery is at least once. A failure can be temporary (database down) or permanent (invalid message).
- **Decision:** `event_id` is written to `processed_events` in the same transaction as the effect, and the offset is committed only after that. A temporary error retries with backoff and never goes to the DLQ. An invalid message goes to the group's DLQ and consumption continues. An unknown event type is ignored.
- **Rejected:** unknown events in the DLQ, which would fill with valid messages on every new contract; recording every event, even unread ones, because at 100 orders/s those commits left the consumers behind.
- **Consequences:** repeating an event changes nothing. The DLQ has no replay. The record must outlive the topic retention (0013).

### 0005: One database per service on the same instance

2026-12-27

- **Context:** no service may depend on another's tables, and the environment has to run on one machine.
- **Decision:** one Postgres, with a database and a user per service and no access to the others. Access through `pgx` and `sqlc`: explicit SQL, generated types.
- **Rejected:** one instance per service. Logical isolation is enough without that cost.
- **Consequences:** no service can read another's database. The instance is a single point: it goes down for all, and one service's load affects the rest.

### 0006: Location over Redis Pub/Sub, not Kafka

2026-12-27

- **Context:** each driver sends a position every few seconds, and each one replaces the previous.
- **Decision:** the position goes to Redis with a TTL and is fanned out by Pub/Sub. It never goes through Kafka or logs.
- **Rejected:** publishing positions to Kafka. Losing one has no effect, so storing and rereading them is useless.
- **Consequences:** a short path that does not fill the topics. Pub/Sub loses messages, which is fine for a position. Facts such as the arrival notice stay in Kafka.

### 0007: Server-sent events to the customer

2026-12-28

- **Context:** the customer page needs status and position as they change, and the token must not end up in logs.
- **Decision:** SSE at `GET /tracking/orders/{id}`, read with `fetch` and an `Authorization` header. Each event `id` is the state itself, and a reconnect sends only the difference.
- **Rejected:** WebSocket, since the PRD asks for SSE and the customer only receives; `EventSource` with the token in the URL or a cookie, since it sends no headers and URLs get logged.
- **Consequences:** any instance can resume a client with no stored history. Reconnecting is page code. If the client ever needs to send data on the same connection, this changes.

### 0008: Postgres decides assignments, Redis is only an index

2026-12-28

- **Context:** a driver must not get two orders, even with several Delivery instances, and Redis can be wiped at any time.
- **Decision:** Redis says who is near. Postgres decides: to assign is to insert into `busy_drivers` (`driver_id` is the key) in the transaction that changes the delivery and writes the event.
- **Rejected:** a lock in Redis, since losing Redis must not give a driver two orders; removing the driver from the index before asking Postgres, which would make Redis more than an index.
- **Consequences:** `FLUSHALL` on Redis does not duplicate a delivery. Each attempt costs a transaction, and a search can lose the race and try the next driver.

### 0009: Synchronous gRPC price quote when creating an order

2026-12-28

- **Context:** Order needs current price and availability, which belong to Restaurant. The price never comes from the customer.
- **Decision:** Order asks Restaurant over gRPC when creating the order and stores the snapshot (name, price, position) with it. It is the only synchronous call between services.
- **Rejected:** replicating the menu through events. The PRD asks for a direct query (RES-4). No deeper comparison was recorded.
- **Consequences:** no menu topic and no copy to go stale. With Restaurant down, no order is created: `503` with `Retry-After`. An item that goes off the menu between quote and accept is rejected, and the order refunded.

### 0010: Real-time gateway with no group and no database

2026-12-28

- **Context:** with several gateway instances, the customer may be connected to any of them, and all need the order status.
- **Decision:** each instance reads every partition of `orders` and `deliveries` with no consumer group, goes back 24 hours on start and keeps state in memory. The public port opens only after it reaches the end of the topics.
- **Rejected:** a consumer group per instance, which leaves orphan groups; a projection in Redis, since Kafka already rebuilds the state; the arrival notice over Redis Pub/Sub, which loses messages.
- **Consequences:** an extra instance needs no setup. Startup is slower the more there is in 24 hours, and an older order returns 404.

### 0011: JWT with one audience per role

2026-12-28

- **Context:** customer, driver, restaurant and Order itself call APIs. There are no user accounts and no login screen.
- **Decision:** HS256 tokens with a shared secret, issued by a command (`make token`), one `audience` per role. Order identifies itself on internal gRPC with a 1-minute service token.
- **Rejected:** RS256, since only a command issued tokens when this was chosen; an unauthenticated internal gRPC port.
- **Consequences:** a token for one role is useless for another. Whoever holds the secret can issue any token: Order and the simulator issue their own. Real authentication is out of scope.

### 0012: The consumer records the notice, another loop sends it

2026-12-29

- **Context:** Notification sends one notice per order fact, never repeated, and the provider can be slow or fail.
- **Decision:** the consumer only records the notice. Another loop reserves the order, drops the transaction, sends in order and marks. The key `order_id:kind` is stored at the provider, so resending does not duplicate.
- **Rejected:** calling the provider inside the consumer, where a slow provider would stall the partition.
- **Consequences:** delivery is at least once with a single effect at the provider. A notice already overtaken by a later one is dropped.

### 0013: Retention of the outbox and processed events

2026-12-28

- **Context:** `outbox` and `processed_events` would grow without limit, and load shows the effect.
- **Decision:** published `outbox` rows are removed after 72 h (`OUTBOX_RETENTION`), and `processed_events` after 14 days (`PROCESSED_EVENTS_RETENTION`). Less than 8 days is refused at startup.
- **Rejected:** keeping `processed_events` for less than the topics, since an event reread after its record is gone would be applied again.
- **Consequences:** the tables stop growing. Raising the topic retention (7 days, the Kafka default) means raising this too.

### 0014: The repository holds only the software

2026-12-29

- **Context:** the project started with code and infrastructure together.
- **Decision:** Kubernetes, GitOps and cloud stay outside. Here: code, contracts, the local `docker compose` environment and CI, which publishes images to GHCR.
- **Rejected:** keeping the infrastructure here. The author wants this repository focused on the software.
- **Consequences:** a newcomer reads only the system. Latency targets on a server remain unmeasured, and the infrastructure has to follow the variables, topics and images defined here.

## Log

What was decided without being in the PRD, for the author to audit.

### By the author

| Date | Decision |
| --- | --- |
| 2026-12-28 | The agent decides what the PRD does not cover and records it here. In `.proto` files, only compatible changes |
| 2026-12-28 | The agent merges PRs with green CI, and the author audits afterwards |
| 2026-12-29 | The author asked the agent for the ADRs, and the milestone plans left the tree |
| 2026-12-29 | The repository holds only the software; the infrastructure and its documents left it |

### Platform and data

| Decision | Rejected | Reason |
| --- | --- | --- |
| Database pools grow to at least 24 in `order`, 16 in `restaurant` and 12 in the other consumers; `pool_max_conns` in the URL wins | One small default for all | Under load, requests waited for a connection long before Postgres was busy |
| Compose Postgres accepts 200 connections | Capping each service's pool | Pools grow with the machine's CPUs, and together they pass 100 |
| Each customer creates 5 orders per second after a burst of 30 (`ORDER_RATE_LIMIT`), the rest get `429` | Counting in Redis, to hold across instances | Order does not use Redis, and a per-instance limit already stops a client in a loop |
| A consumer applies up to 4 orders of a partition at once; events of one order stay in sequence and the offset only advances with no gap | More partitions, or one transaction per batch | One event at a time, the queue grew. Partitions mean recreating topics, and a batch mixes one order's failure with the others' |
| `restaurant` answers up to 4 orders at once | One at a time | It could not keep up with 100 orders/s |
| The consumer reads everything buffered, up to 64 KiB per partition per fetch | A goroutine per partition with its own queue | Parallelism returns when there is a backlog, without handling rebalances |
| A partition that takes over 2 s in a batch is paused, and the consumer goes on with the others | Waiting for all partitions, or pausing every partition on every batch | An event that only retries stalls just its partition |
| Loops are woken after commit, in the same process (relay, driver search, auto answer, notice sender) | `LISTEN/NOTIFY`, or shorter intervals | The wait goes away with no extra query when idle; the interval stays as the guarantee |
| Events a service does not read are acked without a transaction or a `processed_events` row | Recording every event | They are most of `orders`, and with no effect there is nothing to repeat |
| If a handler does not use the transaction, its record commits with `synchronous_commit` off | Waiting for disk on every commit | Losing that row only brings back an event that does nothing |
| Liveness and readiness do not check Postgres or Kafka | Failing the probe when a dependency is down | Restarting does not bring it back, and every replica would go down together |
| No gRPC health service | Including the standard one | `/healthz` and `/readyz` already answer, and it would be a method with no token |
| gRPC streams end as soon as the service starts stopping | Waiting for them | They would burn the 10 s of shutdown on every deploy |

### Order and restaurant

| Decision | Rejected | Reason |
| --- | --- | --- |
| Order waits up to 3 s for the menu quote; with no menu it returns `Retry-After: 5` and reconnects within 5 s | 1 s with a retry inside Order; gRPC's default backoff of up to 120 s | A burst in CI got 503 with the restaurant up, and retrying adds load exactly when it is slow |
| A quote outside the contract (no position, price not in BRL) is a 500 | 503, or storing what came | It is a bug, and retrying does not fix it |
| The quote reads the whole menu and filters in memory | A query for just the requested IDs | Reuses the read use case, and menus are small |
| One quote call; missing items are absent from the response | An error with details per item | Order tells the cases apart without parsing error messages |
| Internal gRPC takes a `larica-service` token | A port with no authentication | Reuses `rpc.Serve`, and no method is left open |
| Each restaurant registers itself, by the token `subject`; reading menus is public | An admin role; a customer token to read | There are no user accounts, and menus hold no personal data |
| The demo menu is a migration | A load script | `make up` stays enough, with the IDs the simulator routes use |
| The auto answer uses the same path as HTTP, one order per transaction, checking again every 200 ms | Answering inside the consumer; batches or `LISTEN` | One code path for status, deadline and race; it is for the demo |
| Accepting checks the menu again; if an item left, the order is rejected and the call gets the conflict | Checking only when the order arrives | The item can leave between arrival and accept |
| An order for an unknown restaurant is rejected with `closed` | `item_unavailable` | The contract has no reason of its own, and the problem is not an item |
| Rejecting again with another reason is the same answer, and the first reason stands; each 409 has its own code | Treating it as a contrary answer; a single code | The event already went out, and the caller knows why it conflicted |
| An accept already rejected stays `rejected` when the order goes to `REFUNDING` | Marking it `cancelled` | The rejection caused the refund, and repeating it still returns 200 |
| `restaurant` is ready only when both HTTP and gRPC accept connections | Ready on the first one | A caller of either must not be refused |
| HTTP menu writes refuse a missing `latitude`, `longitude` or `available` with 422; `GET /restaurants` returns an object and `PUT` returns 200 with what was saved | Assuming zero or `false`; a bare list and 204 | A forgotten field would move a restaurant or hide an item; an object can grow |
| The answer joins the trace through the consumer span stored in `approvals` | The `traceparent` of the Order event | Keeps the restaurant step in the chain |

### Delivery and simulator

| Decision | Rejected | Reason |
| --- | --- | --- |
| Delivery cancels on reading `order.status_changed` | A `delivery.cancel_requested` command | The fact already arrives, in sequence, with no contract change |
| A driver assigned after the `preparing` deadline but before Order expires it is accepted | Ignoring it, like a late accept | Delivery does not know that deadline, and a driver found beats a refund |
| The search deadline counts from the `occurred_at` of the request | From when the message was read | Kafka lag must not stretch the customer's wait |
| `DRIVER_SEARCH_TIMEOUT` and `PICKUP_TIMEOUT` configure the deadlines | Constants | The e2e tests the no-driver case without waiting 2 minutes |
| A driver who misses the pickup deadline goes to the back of that delivery's queue | Excluding them for good | If they are the only one nearby, the order would be stuck |
| Up to 8 searches run at once, and a driver being tried by one is skipped by the others, in memory | One at a time; removing them from Redis first | One at a time cannot keep up with 100 orders/s |
| A search that fails on Redis counts as an attempt, with a 1 s timeout | Retrying at once, forever | With Redis down, the order waits for the next round |
| A driver with no recent position leaves the index when a search finds them | A cleanup loop | The one searching already knows who vanished |
| The service starts even with Redis down, and Redis has no persistence or published port | Requiring it at startup; a volume and port 6379 open | It is only an index of last positions |
| A position more than 5 s ahead or 30 s late is dropped | Only requiring order | An old ping would count after Redis forgot the driver |
| The speed filter allows 100 m extra, and one position only blocks the next for 20 s | An exact limit with no expiry | A still phone seems to move, and a bad fix must not trap the driver |
| A Lua script writes the position, checking the last one | Comparing in each stream's memory | The filter holds across connections and instances |
| The driver stream ends when the token expires; with Postgres down it says nothing about the delivery | Waiting for the 5-minute reconnect; answering "no delivery" | Access ends on time, and the driver must not drop an order that is still theirs |
| Recorded simulator routes, re-recorded with `make routes` (real OSRM routes since 2026-12-30) | Querying OSRM at run time | The demo runs offline |
| The simulator repeats the catalog coordinates, and a test checks they match | Importing Order's catalog | A service does not import another's `internal/` |
| At most 50 drivers per simulator connection | 100, the usual concurrent call limit | With the connection full of streams, pickup confirmations would wait forever |

### Real time, notices and page

| Decision | Rejected | Reason |
| --- | --- | --- |
| The gateway also reads `deliveries` | A notice over Redis Pub/Sub | Pub/Sub loses messages, and the notice is a requirement |
| Only the gateway's hub loop talks to Redis | Reading Redis per client request | Status does not slow down with Redis out |
| The gateway forgets an unfinished order after 24 h | Keeping it forever | Memory would grow without limit |
| A message the gateway cannot read is skipped and counted in `larica_skipped_messages_total` | DLQ | It has no group and no effect to redo |
| The gateway creates no spans for reading or for `/tracking/` | A span per event and per connection | It would only add noise |
| A customer may get positions up to 1 s after delivery | Marking the end in Redis | The page already ignores positions of finished orders |
| A position read from the Redis key does not count in the latency metric | Measuring every send | It can be 60 s old |
| Two-way driver stream; the page uses `fetch` with a header | Polling; `EventSource` with the token in the URL | One connection, and the token stays out of logs |
| Leaflet | MapLibre GL | One marker does not need WebGL, and the DOM is easy to test |
| Customer tokens keep the `larica` audience and driver tokens use `larica-driver` | Renaming to `larica-customer` | Issued tokens stay valid |
| `make token` with both `DRIVER` and `RESTAURANT` uses `DRIVER` | Refusing | Same rule as `DRIVER` over `CUSTOMER` |
| The notice sender reserves an order for 30 s and sends within 20 s, keeping attempts in `orders.attempts`; it picks the oldest pending notice by a partial index | Keeping the wait in memory; a `has_pending` column | Backoff holds across instances and restarts, and the cost does not grow with the queue |
| The order owner is stored even when the event is too old for a notice | Dropping the whole event | A recent `driver_nearby` would wait forever for an owner |
| The simulated provider is a log | Mailpit and test email | The system has no one's email |
| The page calls the APIs with CORS; `WEB_ORIGIN` is one origin, `GET` and `POST`, no credentials, empty turns it off | `realtime` as a proxy; a list or `*` | A proxy would be another synchronous call, and the token travels in a header |
| `realtime` takes `ORDER_API_URL` and `RESTAURANT_API_URL`, writes them into the page and allows them in `connect-src` | Fixed addresses in JavaScript | Host and port change by environment |
| The page at `/tracking/` is public and only the stream needs a token; a link with only a token orders, with the address starting at Praça da Sé and adjusted on the map | A login screen, or coordinate fields | Login is out of scope, and nobody types coordinates |
| The `Idempotency-Key` is stored with the order body and changes only with it | A new key per click | Retrying after an error or reload does not create a second order |
| Instrument Serif and Geist vendored, with `font-src 'self'`; ivory, black and dark green, no gradient, grey map | System or CDN fonts; the earlier orange | The author asked for a clean look |
| Map tiles are requested with `referrerPolicy: origin` | No `Referer` | OpenStreetMap's usage policy requires it |

### CI, tests and load

| Decision | Rejected | Reason |
| --- | --- | --- |
| Images go to GHCR, `linux/amd64` and `linux/arm64`, and CI publishes the same file it scanned | ECR; rebuilding in the publish job | No cloud access needed, and the published digest is the scanned one |
| Trivy scans images; only a critical vulnerability with a published fix blocks | Registry scanning; blocking unfixed ones | It blocks before publishing, and `main` never stalls with nothing to update |
| Grafana Tempo keeps traces for 14 days, opened through a panel (`/d/larica-traces`) | Jaeger; Explore with an Editor role | One Grafana, read-only anonymous access, bounded disk |
| The `e2e` job may take up to 45 min | Splitting it | Splitting would save about 2 min and start the environment twice |
| Page tests run the real Go handler behind a Node proxy, and live tests have their own config (`live.config.js`) | Serving files from Node; mixing the two | Policy and template cannot drift, and `make web-test` stays fast without Docker |
| `make demo` moves drivers at 4x and prints the link Playwright opens (menu link on stderr); page tests use 6x | Compose's 40x; the test building its own link | At 40x the ride ends before anyone opens it, and CI catches a broken demo |
| Compose runs 30 drivers at 40x with a ping every second | Real speed | An order arrives in about 20 s, within the scenarios' deadlines |
| Load smoke in CI has no latency limit, and `make chaos` stays out of CI | p95 in CI; one more job per PR | Shared runners vary, and chaos takes almost 20 minutes |
| k6 creates customers, the simulator creates drivers, each virtual user is a customer | k6 with gRPC; turning the rate limit off | The simulator already follows routes, and real load comes from many customers |
| Tracking is an option of `orders.js` (`TRACKING_URL`), and the k6 script is tested in `go test` against a fake API | A separate script; only the smoke run | No duplication, and it proves each broken limit fails the command |
| An order gets up to 240 s to reach a final status, and `cancelled` counts | Requiring `delivered` | A refunded order is not stuck |
| Each ladder stops at its first broken step, and the other still runs | Stopping everything | The report would lose the driver numbers |
| Order steps use 40 drivers per order per second; driver steps run 3 orders/s with a ping every 4 s | Compose's fleet of 30 | A delivery takes about 28 s on the recorded streets, and too few drivers would measure the fleet |
| A step also fails if over 1% of orders are not created, no ping is measured or a driver is missing | Only k6 limits | The step would pass without applying the load |
| `make load` uses the Compose project `larica-load` and wipes its volumes between steps | Reusing `make up`'s | Local data is left alone |
| The checker is Go, separate from the tests, and reads two databases; chaos creates orders in Go | Loose queries; the API only; k6 | The same code judges any environment, and charges only show in Payment |
| Chaos does not demand one notice per order when pings stop | Always demanding it | A notice is lost without pings |
| The slow follower test waits for delivery to finish before reading | Rerunning the job, or reading until position 5 | It was racing itself, and looping would weaken the assertion |
| Two tests that only ran on kind became Compose tests | Deleting them with kind | They prove the software, not the cluster |
