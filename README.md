# larica

Event-driven food delivery platform in Go. Kafka, saga orchestration, real-time tracking, GitOps on EKS.

> Work in progress. Current milestone: M1 (Order, Payment and Kafka on Docker Compose).

- [Product requirements](docs/PRD.md) (Portuguese)
- [M1 plan](docs/M1.md) (Portuguese)

Study project. All payments are simulated.

## Development

Requires Go 1.27 and Docker.

```sh
make up          # builds and starts everything, with random local secrets in .env
make lint test   # linters and tests, against real containers
make proto       # validates the contracts and regenerates gen/
make sqlc        # regenerates the code of the SQL queries
make help        # everything else
```

### Placing an order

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
```

`GET /orders/{id}` shows the status and `POST /orders/{id}/cancel` cancels it.
