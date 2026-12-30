# larica

[![CI](https://github.com/samuka7abr/larica/actions/workflows/ci.yml/badge.svg)](https://github.com/samuka7abr/larica/actions/workflows/ci.yml)

Food delivery platform in Go: event-driven microservices, an orchestrated saga and live tracking of the driver on a map.

![Go](https://img.shields.io/badge/Go_1.27-00ADD8?logo=go&logoColor=white)
![Apache Kafka](https://img.shields.io/badge/Apache_Kafka-231F20?logo=apachekafka&logoColor=white)
![PostgreSQL](https://img.shields.io/badge/PostgreSQL_17-4169E1?logo=postgresql&logoColor=white)
![Redis](https://img.shields.io/badge/Redis_8-FF4438?logo=redis&logoColor=white)
![gRPC](https://img.shields.io/badge/gRPC_%2B_Protobuf-244C5A)
![Docker](https://img.shields.io/badge/Docker_Compose-2496ED?logo=docker&logoColor=white)
![OpenTelemetry](https://img.shields.io/badge/OpenTelemetry-000000?logo=opentelemetry&logoColor=white)
![Prometheus](https://img.shields.io/badge/Prometheus-E6522C?logo=prometheus&logoColor=white)
![Grafana](https://img.shields.io/badge/Grafana_%2B_Tempo-F46800?logo=grafana&logoColor=white)
![Leaflet](https://img.shields.io/badge/Leaflet-199900?logo=leaflet&logoColor=white)
![k6](https://img.shields.io/badge/k6-7D64FF?logo=k6&logoColor=white)
![GitHub Actions](https://img.shields.io/badge/GitHub_Actions-2088FF?logo=githubactions&logoColor=white)

A customer orders, pays, the restaurant accepts, the nearest free driver picks it up, and the customer watches it arrive. The product is the pretext: the point is to show a distributed system that stays correct under load and under failure.

<p align="center">
  <img src="docs/images/demo.gif" alt="An order made on the web app and the driver followed on the map until the delivery" width="300">
  <br>
  <sub>An order on the local environment, recorded by <code>make gif</code>. The trip is sped up, and the simulated driver follows <a href="#what-is-simulated">synthetic routes</a>.</sub>
</p>

It is a study project. Payments, restaurants' answers, drivers and notifications are [simulated](#what-is-simulated). This repository holds only the software; infrastructure is out of its scope.

**Contents:** [Architecture](#architecture) · [Running it](#running-it) · [The web app](#the-web-app) · [Traces and dashboards](#a-real-order-traced-and-measured) · [Performance](#performance) · [Failure](#breaking-it) · [Development](#development) · [Documentation](#documentation)

## Architecture

Order owns the saga. It publishes a command, waits for the reply and is the only service that changes the status of an order. The single synchronous call between services is the price quote.

```mermaid
flowchart LR
    client[Customer] -->|HTTP| order[Order]
    client -->|HTTP: menus| restaurant[Restaurant]
    order -->|gRPC: prices| restaurant
    order -->|orders| kafka[[Kafka]]
    kafka -->|payments, restaurants, deliveries| order
    kafka <--> payment[Payment]
    kafka <--> restaurant
    kafka <--> delivery[Delivery]
    drivers["Drivers (simulator)"] <-->|gRPC stream| delivery
    delivery -->|positions| redis[(Redis)]
    redis --> realtime[Real-time gateway]
    kafka --> realtime
    kafka --> notification[Notification]
    realtime -->|SSE| client
```

| Service | What it does |
| --- | --- |
| `order` | HTTP API, saga, deadlines and compensation |
| `payment` | At most one charge and one refund per order |
| `restaurant` | Menus, price quotes over gRPC and the answer to each order |
| `delivery` | Gives each order to the nearest free driver and follows it to the door |
| `realtime` | Streams status and driver position (SSE) and serves the web app |
| `notification` | One notice of each kind per order |

What holds it together:

- **[Transactional outbox](docs/adr/0003-outbox-relay.md):** a change and its events are written in one transaction, and a relay publishes them in order. Nothing is lost while Kafka is down.
- **[Idempotent consumers](docs/adr/0004-consumidor-idempotente.md):** each event is recorded in the transaction of its effect, so a repeated delivery changes nothing.
- **[Compensation](docs/adr/0001-saga-orquestrada.md):** a rejection, a timeout or a cancellation after the payment leads to a refund.
- **[One database per service](docs/adr/0005-um-database-por-servico.md):** each with its own user, without access to the others.
- **Tracing:** an order is one OpenTelemetry trace, from the request to the delivery, across Kafka, and every log has its `trace_id`.

## Running it

Requires Go 1.27 and Docker with Compose. One command builds and starts everything, with random local secrets in `.env`:

```sh
make up
```

Then watch an order from start to end:

```sh
make demo
```

It creates an order and prints the link of its page and, after it, the link of the menu. The driver goes to the restaurant, then to the customer, and the page warns once when they are arriving. `SIM_SPEEDUP=1 make demo` drives at the speed of a real motorcycle.

`make down` stops everything and `make clean` also deletes the data.

### Using the API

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
```

`POST /orders/<id>/cancel` cancels it until the restaurant accepts. The menus are public, on <http://localhost:8081/restaurants>. `make token` also takes `CUSTOMER=name`, `DRIVER=name` or `RESTAURANT=id`.

The restaurants of the demonstration answer by themselves. To answer by hand:

```sh
RESTAURANT_AUTO_ANSWER=false make up
TOKEN=$(make -s token RESTAURANT=burger-house)

curl "localhost:8081/restaurants/burger-house/orders?status=pending" -H "Authorization: Bearer $TOKEN"
curl -X POST localhost:8081/restaurants/burger-house/orders/<id>/accept -H "Authorization: Bearer $TOKEN"
```

### Observability

| Dashboard | What it shows |
| --- | --- |
| <http://localhost:3000/d/larica> | Consumer lag, saga duration, compensation rate and dead letters |
| <http://localhost:3000/d/larica-realtime> | Latency from a driver's ping to the customer, who is connected, pings by result, time to assign and stuck orders |
| <http://localhost:3000/d/larica-traces> | The trace of one order: type its ID, click the trace ID and choose *Show the trace below* |

## The web app

A mobile-first page served by the gateway, in Portuguese: pick a restaurant, fill the cart, set the delivery address on the map and follow the driver live. It is plain HTML, CSS and JavaScript with a vendored Leaflet, without a framework or a build step. Updates arrive by [server-sent events](docs/adr/0007-sse.md), not WebSocket.

The link is `http://localhost:8082/tracking/#token=<token>`, built from `make -s token`. The part after `#` never reaches the server.

| Restaurants | Menu | Cart | On the way | Arriving, dark theme |
| --- | --- | --- | --- | --- |
| <img src="docs/images/web-home.png" alt="List of restaurants" width="180"> | <img src="docs/images/web-menu.png" alt="Menu of a restaurant" width="180"> | <img src="docs/images/web-cart.png" alt="Cart and delivery address on the map" width="180"> | <img src="docs/images/web-tracking.png" alt="Driver on the map" width="180"> | <img src="docs/images/web-arrival-dark.png" alt="Warning that the driver is arriving" width="180"> |

On a wide screen the map stays at the side:

![The order followed on a desktop screen](docs/images/web-tracking-desktop.png)

The pictures of the app use made up positions. `cd test/web && npm ci && npx playwright install chromium && npx playwright test --config screenshots.config.js` takes them again, with the background of the map from OpenStreetMap (`TILES=` leaves it out).

## A real order, traced and measured

One order is one trace, across the services and Kafka:

![Trace of one order](docs/images/trace.png)

The platform with orders going through it, some of them refused by the restaurant and refunded:

![Dashboard of the saga: consumer lag, saga duration, compensation rate and dead letters](docs/images/dashboard.png)

<details>
<summary>Real-time dashboard</summary>

![Dashboard of real-time tracking: ping latency, connections, pings, time to assign and oldest open order](docs/images/dashboard-realtime.png)

</details>

## Performance

**Local reference only.** One 4 CPU, 16 GiB machine ran the load generator, Kafka, Postgres and all services with Docker Compose. It does not prove anything about a server, which has not been measured yet.

| Orders/s | Drivers | p95 of `POST /orders` | Errors | Within limits |
| --- | --- | --- | --- | --- |
| 10 | 300 | 8 ms | 0% | yes |
| 25 | 750 | 13 ms | 0% | yes |
| 50 | 1500 | 24 ms | 0% | yes |
| 100 | 3000 | 51 ms | 0% | no: the saturated machine could not generate 10% of the orders |

With 3 orders/s, up to 5000 connected drivers stayed within every limit, with the p99 from a ping to the customer's stream at 0.1 s or less (network to the client not included). Method, resource usage and raw results are in the [load report](docs/CARGA.md) (Portuguese); `make load` repeats it.

## What is simulated

| Piece | Stand-in |
| --- | --- |
| Payment provider | Records charges and refunds; can decline, fail and lag |
| Restaurant staff | Answer each order automatically, or by hand over HTTP |
| Drivers | A process that moves them along recorded routes. The routes in the repository are synthetic (`make routes` records real ones from OSRM) |
| Notifications | Written to the log: `docker compose logs notification` |
| Login | Test JWTs made by `make token` |

## Breaking it

```sh
PAYMENT_DECLINE_RATE=1 make up      # every payment is declined
RESTAURANT_REJECT_RATE=0.5 make up  # half of the orders are refunded
SIM_DRIVERS=0 make up               # there is never a driver
docker compose stop payment         # orders wait, then go on or expire
```

`make chaos` injects one failure per test under load (killed services, Kafka, Postgres or Redis down, a cut network) and then checks the invariants: no order lost, no double charge, one refund per cancelled charge, nothing stuck. One of those runs found a real bug, written up in a [postmortem](docs/POSTMORTEM.md) (Portuguese).

## Development

```sh
make lint test   # linters and tests, against real containers
make web-test    # the page alone, without the system
make e2e         # end-to-end scenarios, needs Node and the Chromium of Playwright
make proto       # validates the contracts and regenerates gen/
make sqlc        # regenerates the code of the SQL queries
make help        # everything else
```

The browser tests need it once: `cd test/web && npm ci && npx playwright install chromium`.

To add a module or a service, follow [AGENTS.md](AGENTS.md) (Portuguese).

## Documentation

In Portuguese, indexed in [docs/](docs/README.md):

- [Architecture](docs/ARQUITETURA.md): events, deadlines, races, real-time protocol and known limits
- [Decision records](docs/README.md#adrs)
- [Product requirements](docs/PRD.md)
- [Load report](docs/CARGA.md) and [postmortem](docs/POSTMORTEM.md)
