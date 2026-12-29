# larica

Event-driven food delivery platform in Go. Kafka, saga orchestration, real-time tracking, GitOps with Helm and Argo CD.

> Work in progress. M1 (Order, Payment and Kafka on Docker Compose) is done. Current milestone: M2 (cloud).

- [Product requirements](docs/PRD.md) (Portuguese)
- [Decisions made along the way](docs/DECISOES.md) (Portuguese)
- [M1 plan](docs/M1.md) and [M2 plan](docs/M2.md) (Portuguese)

Study project. All payments are simulated. The infrastructure lives in another repository: larica is the workload that validates it.

## Running it

Requires Go 1.27 and Docker with Compose. One command builds and starts everything, with random local secrets in `.env`:

```sh
make up
```

Place an order and follow it:

```sh
TOKEN=$(make -s token)

curl -i localhost:8080/orders \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -d '{
    "restaurant_id": "burger-house",
    "items": [{"menu_item_id": "classic-burger", "quantity": 2}],
    "dropoff": {"address": "Rua Augusta, 100", "latitude": -23.55, "longitude": -46.66}
  }'

curl localhost:8080/orders/<id> -H "Authorization: Bearer $TOKEN"
curl -N localhost:8081/tracking/orders/<id> -H "Authorization: Bearer $TOKEN"  # follows it (SSE)
```

A simulated driver takes the order in well under a minute. There are 20 of them, riding 20 times faster than real ones (`SIM_DRIVERS`, `SIM_SPEEDUP`).

The dashboard at <http://localhost:3000/d/larica> shows consumer lag, saga duration, compensation rate and dead letters.

`POST /orders/<id>/cancel` cancels it until the restaurant accepts. `make down` stops everything and `make clean` also deletes the data.

## How it works

Order owns the saga. It publishes a command, waits for the reply and is the only service that changes the status of an order.

```mermaid
flowchart LR
    client[Customer] -->|HTTP| order[Order]
    order -->|orders| kafka[[Kafka]]
    kafka -->|payments, restaurants, deliveries| order
    kafka <--> payment[Payment]
    kafka <--> restaurant["Restaurant (stub)"]
    kafka <--> delivery[Delivery]
    drivers["Drivers (simulator)"] <-->|gRPC| delivery
    delivery -->|positions| redis[(Redis)]
    kafka --> realtime[Real-time gateway]
    realtime -->|SSE| client
```

- **Outbox:** a change and its events are written in one transaction, and a relay publishes them in order. Nothing is lost while Kafka is down.
- **Idempotent consumers:** each event is recorded in the transaction of its effect, so a repeated delivery changes nothing.
- **Compensation:** a rejection, a timeout or a cancellation after the payment leads to a refund.
- **Tracing:** an order is one OpenTelemetry trace, from the request to the delivery. It crosses Kafka inside the events, and every log has its `trace_id`.
- **Isolation:** each service has its own database and user, without access to the others.

## Status

| Service | State |
| --- | --- |
| Order | Done for M1: HTTP API, saga, deadlines and compensation. The menu is fixed in memory until M5 |
| Payment | Done: at most one charge and one refund per order, against a simulated provider |
| Restaurant | Stub: accepts every order, or rejects a configurable share. Real in M5 |
| Delivery | Gives each order to the nearest free driver, follows them over gRPC and announces the arrival. The drivers are simulated |
| Real-time gateway | Streams the status of an order (SSE) |
| Notification | Not started (M5) |

## Breaking it

```sh
PAYMENT_DECLINE_RATE=1 make up      # every payment is declined
RESTAURANT_REJECT_RATE=0.5 make up  # half of the orders are refunded
SIM_DRIVERS=0 DRIVER_SEARCH_TIMEOUT=5s make up  # no driver: orders are refunded
docker compose stop payment         # orders wait, then go on or expire
```

`make e2e` starts everything and runs scenarios like these, including one minute without Payment and every event delivered twice.

## Development

```sh
make lint test   # linters and tests, against real containers
make e2e         # end-to-end scenarios, about 2 minutes
make proto       # validates the contracts and regenerates gen/
make charts      # lints, renders and checks the Helm charts
make sqlc        # regenerates the code of the SQL queries
make help        # everything else
```
