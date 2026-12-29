# larica

Event-driven food delivery platform in Go. Kafka, saga orchestration, real-time tracking, GitOps with Helm and Argo CD.

> Work in progress. The main flow runs end to end with no stub (M5). What is still open in the plans of M2 to M4 needs the cloud or the cluster.

- [Product requirements](docs/PRD.md) (Portuguese)
- [Decisions made along the way](docs/DECISOES.md) (Portuguese)
- [What the cluster must provide](docs/PLATAFORMA.md) (Portuguese)
- [Load test report](docs/CARGA.md) and [postmortem of a failure found by the chaos tests](docs/POSTMORTEM.md) (Portuguese)
- Plans of each milestone: [M1](docs/M1.md), [M2](docs/M2.md), [M3](docs/M3.md), [M4](docs/M4.md) and [M5](docs/M5.md) (Portuguese)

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
```

The dashboard at <http://localhost:3000/d/larica> shows consumer lag, saga duration, compensation rate and dead letters.
The one at <http://localhost:3000/d/larica-realtime> shows the latency from a driver's ping to the customer, who is connected, the pings by result, the time to assign a driver and the orders that are stuck.

To see the trace of an order, open <http://localhost:3000/d/larica-traces>, type its ID, click the trace ID and choose *Show the trace below*. Traces reach Grafana Tempo about 10 seconds after the fact.

`make token` also takes `CUSTOMER=name`, `DRIVER=name` or `RESTAURANT=id`.

### Answer as the restaurant

The menus are public, on <http://localhost:8081/restaurants>. Order asks Restaurant for the price of each item when the order is created, so a new price is for the next orders. With Restaurant down, a new order gets 503. The restaurants of the demonstration answer by themselves. To answer by hand:

```sh
RESTAURANT_AUTO_ANSWER=false make up
TOKEN=$(make -s token RESTAURANT=burger-house)

curl "localhost:8081/restaurants/burger-house/orders?status=pending" -H "Authorization: Bearer $TOKEN"
curl -X POST localhost:8081/restaurants/burger-house/orders/<id>/accept -H "Authorization: Bearer $TOKEN"
```

### Order on the page

`make demo` also prints a link that ends in `#token=...`, without an order. It opens the menu: choose the restaurant and the items, tap the map to move the delivery address, and the same page follows the order. The same link can be built by hand, with `make -s token`:

```
http://localhost:8082/tracking/#token=<token>
```

The page calls Order and Restaurant from the browser, which only those two allow for the origin in `WEB_ORIGIN`. What the customer is told along the way is in `docker compose logs notification`: there is no e-mail, the provider is simulated.

### Watch the driver

```sh
make demo
```

It starts everything, with slower drivers than usual, creates an order and prints the link of its page (and, after it, the link of the menu). Open it in a browser: the driver goes to the restaurant, then to the customer, and the page warns once when they are arriving. The link has a token in the part after `#`, which never reaches the server.

`SIM_SPEEDUP=1 make demo` drives at the speed of a real motorcycle.

`POST /orders/<id>/cancel` cancels it until the restaurant accepts. `make down` stops everything and `make clean` also deletes the data.

## A real order, traced and measured

The two screenshots of this section are still to be taken.

<!-- Uncomment each line once its file exists.
![The trace of one order across the services](docs/images/trace.png)
![The dashboard of the platform with orders going through it](docs/images/dashboard.png)
-->

To take them, on a machine with a browser:

1. `make demo` starts everything and creates an order. Its ID is the `order=` part of the link it prints.
2. Wait for the page of the link to say the order was delivered. Open <http://localhost:3000/d/larica-traces>, type the ID, click the trace ID and choose *Show the trace below*. Save the screenshot as `docs/images/trace.png`.
3. `RESTAURANT_REJECT_RATE=0.3 make load-smoke` sends 150 orders, some of them refused, so that the compensation panel has data. Open <http://localhost:3000/d/larica>, choose the last 15 minutes and save the screenshot as `docs/images/dashboard.png`.

`make up` puts the restaurant back to accepting every order.

## How it works

Order owns the saga. It publishes a command, waits for the reply and is the only service that changes the status of an order.

```mermaid
flowchart LR
    client[Customer] -->|HTTP| order[Order]
    client -->|HTTP: menus| restaurant
    order -->|gRPC: prices| restaurant
    order -->|orders| kafka[[Kafka]]
    kafka -->|payments, restaurants, deliveries| order
    kafka <--> payment[Payment]
    kafka <--> restaurant["Restaurant"]
    kafka <--> delivery["Delivery"]
    drivers["Drivers (simulator)"] <-->|gRPC| delivery
    delivery -->|positions| redis[(Redis)]
    redis --> realtime["Real-time gateway"]
    kafka --> realtime
    kafka --> notification[Notification]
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
| Order | Done for M1: HTTP API, saga, deadlines and compensation |
| Payment | Done: at most one charge and one refund per order, against a simulated provider |
| Restaurant | Done: menus, prices over gRPC, and the answer to each order, by itself or over HTTP |
| Delivery | Done: gives each order to the nearest free driver, and follows the pickup and the delivery |
| Real-time gateway | Streams the status of an order and the position of its driver (SSE), and serves the tracking page |
| Notification | Done: one notice of each kind per order, written to the log by a simulated provider |

## Breaking it

```sh
PAYMENT_DECLINE_RATE=1 make up      # every payment is declined
RESTAURANT_REJECT_RATE=0.5 make up  # half of the orders are refunded
SIM_DRIVERS=0 make up               # there is never a driver
docker compose stop payment         # orders wait, then go on or expire
```

`make e2e` starts everything and runs scenarios like these, including one minute without Payment, every event delivered twice and a cancellation while the restaurant has not answered. It also follows orders on the page in a browser, restarting services during the delivery. `make kind-scenarios` runs the same scenarios on Kubernetes, in a kind cluster installed from Git by Argo CD, behind Envoy Gateway.

## Development

```sh
make lint test   # linters and tests, against real containers
make e2e         # end-to-end scenarios, about 6 minutes; also needs Node and the Chromium of Playwright
make kind-e2e    # the same system on Kubernetes, in a disposable kind cluster
make kind-scenarios  # the scenarios of e2e on that system, about 30 minutes
make proto       # validates the contracts and regenerates gen/
make charts      # lints, renders and checks the Helm charts
make sqlc        # regenerates the code of the SQL queries
make help        # everything else
```

`make kind` only starts the cluster, with the API on the same port as Compose, so stop one before starting the other. `make kind-down` deletes it. Nothing else has to be installed: kind and Helm run through Go, and the cluster never touches your own kubeconfig.
