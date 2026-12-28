# larica

Event-driven food delivery platform in Go. Kafka, saga orchestration, real-time tracking, GitOps on EKS.

> Work in progress. Current milestone: M1 (Order, Payment and Kafka on Docker Compose).

- [Product requirements](docs/PRD.md) (Portuguese)
- [M1 plan](docs/M1.md) (Portuguese)

Study project. All payments are simulated.

## Development

Requires Go 1.27 and Docker.

```sh
make up          # Postgres and Kafka, with random local secrets in .env
make lint test   # linters and tests, against real containers
make proto       # validates the contracts and regenerates gen/
make sqlc        # regenerates the code of the SQL queries
make help        # everything else
```
