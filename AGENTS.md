# Developer guide for larica

`larica` is an event-driven food delivery platform in Go. This guide is for people and agents. Before changing anything, read [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md). The reasons behind the choices are in [`docs/DECISIONS.md`](docs/DECISIONS.md), and the product is in [`docs/PRD.md`](docs/PRD.md). If the code and a document disagree, stop and ask.

## Workflow

1. One change per branch and PR. Aim for up to 400 lines, not counting `gen/` and `sqlcgen/`.
2. Write the test cases first, then the implementation.
3. Run `make lint test`. Changed `proto/`: `make proto`. Changed a query or migration: `make sqlc`. Generated code is committed.
4. Changed compose, a flow between services or the page: run `make e2e`.
5. The PR description says what changed, the most debatable decision with the rejected alternative, how to test and what was left out.
6. Merge only with green CI and the author's permission. Never push straight to `main`.

A decision made along the way goes in the log of [`docs/DECISIONS.md`](docs/DECISIONS.md#log). If it changes the architecture, it gets a numbered record there.

## Commands

| Command | What it does |
| --- | --- |
| `make up` / `make down` / `make clean` | Start, stop, or stop and erase data |
| `make lint test` | Linters and tests, with real containers |
| `make proto` / `make proto-breaking` | Generate contracts and check compatibility with `main` |
| `make sqlc` | Generate query code |
| `make e2e` | End-to-end scenarios (needs Node and Playwright's Chromium) |
| `make web-test` | The page only, without the system |
| `make demo` | Create an order and print the link that tracks it |
| `make chaos` / `make load` | Injected failures and load measurement |
| `make token` | Test JWT (`CUSTOMER=`, `DRIVER=` or `RESTAURANT=`) |

`make help` lists the rest.

## Layout

```
cmd/<service>/                 entry point: reads the environment and wires the parts
internal/<service>/domain/     rules, with no Kafka, Postgres or HTTP
internal/<service>/app/        use cases
internal/<service>/adapters/   what talks to the world:
    events/                    Kafka edge: decodes and encodes Protobuf
    pg/                        migrations, queries, sqlcgen and repository
    httpapi/  grpcapi/         HTTP and gRPC
    positions/  provider/      Redis and simulated providers
internal/platform/             what every service uses
proto/  gen/                   contracts and generated code
compose/                       local configuration and observability
test/                          e2e, saga, load, chaos and page
```

## Architecture rules

- **Database:** each service only reaches its own.
- **Outbox:** the state change and the event are written in one transaction (`outbox.Write`). No handler publishes straight to Kafka.
- **Relay:** one active instance per service, by advisory lock. A row is marked only after Kafka's ack.
- **Idempotent consumer:** the effect uses only the transaction the handler receives, where `event_id` is also written.
- **Consume failures:** a temporary error retries with backoff and never goes to the DLQ. An invalid message (`consumer.ErrInvalid`) goes to the DLQ.
- **Kafka:** the key is always the `order_id`. Each topic has one producer.
- **Order status:** only Order changes it, only through the state machine, with the row locked in the transaction.
- **Dependency direction:** `adapters/` imports `app/`, `app/` imports `domain/`, and `domain/` imports nothing from the project. A use case declares in `app/ports.go` what it needs (database, provider, index), and `cmd/` plugs in the adapter. `depguard` enforces it. The only adapter that imports another is `pg`, which uses `events` to write state and event in one transaction. The simulator is the exception: it is only a gRPC client, and its `app/` speaks the contract directly.
- **Services:** one never imports another's `internal/`. The only synchronous call is the price quote, from Order to Restaurant.
- **Money:** `int64` in cents. Never float. The price never comes from the customer.
- **Contracts:** compatible changes only. A removed field number becomes `reserved`. Generated types do not enter the domain.
- **Location:** never through Kafka or logs.
- **Scope:** the repository holds only software. Kubernetes, Terraform and cloud do not belong here.

## Code

- Everything is in English: code, comments, commits and documents. Commits follow Conventional Commits.
- Clock and ID generator are injected. Event IDs are UUIDv7.
- Integration tests use real Postgres, Kafka and Redis (`internal/platform/testenv`), no database mocks. `time.Sleep` is forbidden: wait for the condition with `testenv.Eventually`.
- All I/O takes a `context.Context`. Log with `slog`, with `order_id` and `event_id` when they exist. No personal data in logs.
- Configuration comes from environment variables, read in `cmd/` with `service.Env` and `service.EnvOr`.

## New service

`payment` is the smallest full example of a service that consumes and publishes. In order:

1. **Contract.** Events in `proto/larica/events/<name>/v1/`, with an envelope holding `EventMetadata` and a `oneof payload`. The metadata `type` is the field name (`payment_refund_requested` becomes `payment.refund_requested`). `make proto`.
2. **Domain** in `internal/<name>/domain/`, tests first.
3. **Database.** Migrations in `internal/<name>/adapters/pg/migrations/` (goose), queries in `queries.sql`, an entry in `sqlc.yaml` and `make sqlc`. `Migrate` calls `worker.Migrate` and the service's migrations.
4. **Use cases** in `app/`, taking clock and ID generator, with interfaces in `app/ports.go`. `Tx` is what the use case does inside a transaction, and `pg.In` binds it to the consumer's. Write state and event in one transaction.
5. **Edge** in `adapters/events/`: `consumer.NewFilteredRoute` for what the service reads, `Encode` for what it publishes. The route takes `pg.In` to hand the `Tx` to the use case.
6. **Binary** in `cmd/<name>/main.go`: `service.Main`, `postgres.Open`, migrations, `ready()` and `worker.Run` (consumer, relay and cleanup). With an API, run both with `service.RunAll`.
7. **Lint.** In `.golangci.yml`, an `only-<name>` rule and the service's `domain/` in the `allow` list of the `app` rule.
8. **Local environment:**
   - `compose.yaml`: the service, and in `postgres` its name in `SERVICES` and the `<NAME>_DB_PASSWORD` password
   - `scripts/env.sh`: the same password
   - `compose/kafka/topics.txt`: the new topic and the DLQs `<topic>.<name>.dlq`
   - `compose/prometheus/prometheus.yml`: the `<name>:9100` target
9. **CI.** The name in the `images` and `publish` matrices of `.github/workflows/ci.yml`.
10. **System tests.** The group in `test/e2e/e2e_test.go` and `test/chaos/degraded_test.go`, the list in `test/chaos/outage_test.go` and, if it joins the order trace, `test/e2e/tracing_test.go`. If it touches the saga, `test/saga`.
11. **Documents.** `docs/ARCHITECTURE.md`, the README and, if it applies, a decision record.

The database is only created on an empty volume: after adding a service, run `make clean` before `make up`.

A module that fits inside an existing service (a route, an event, a use case) follows steps 1 to 5 inside its folder. A new service only when it has its own data and life cycle.

## Stop and ask before

- Changing an order status, a PRD requirement or a recorded architecture decision
- Making an incompatible change to a `.proto`
- Adding a new dependency, service or tool
- Changing or deleting a test to make it pass

## Never

- Commit a secret, not even a test one
- Run any command against an environment outside your machine
