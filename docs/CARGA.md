# Teste de carga

Gerado por `make load`. Não edite à mão acima de "Cluster do autor".

Os números saem de uma máquina em que o gerador, o Kafka, o Postgres e os serviços dividem tudo. São **só uma referência** e não provam as metas do PRD no EKS.

| | |
| --- | --- |
| Data | 2026-12-29 |
| Ambiente | Docker Compose |
| Máquina | 4 CPUs, linux/amd64, 16 GiB de RAM |
| Commit | `51e6b4d` |
| Comando | `make load` |
| Duração de cada degrau | 3m0s |

Limites por degrau: p95 de `POST /orders` abaixo de 300 ms, menos de 1,00% de erro, nenhum pedido sem estado final, no máximo 1,00% dos pedidos não criados pelo gerador, p99 do ping abaixo de 1 s, todos os entregadores conectados e o verificador de invariantes sem violação. O p99 do ping vai até a escrita no SSE e não inclui a rede até o cliente. Ele sai de um histograma cujo primeiro balde é 0,1 s: um valor de 0,10 quer dizer 0,1 s ou menos.

## Degraus de pedidos

| Pedidos/s | Entregadores | p95 pedido (ms) | p99 ping (s) | Erros | Entregues | Cancelados | Sem estado final | Limites |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 10 | 300 | 7 | 0,10 | 0,00% | 1801 | 0 | 0 | ok |
| 25 | 750 | 9 | 0,10 | 0,00% | 4501 | 0 | 0 | ok |
| 50 | 1500 | 15 | 0,10 | 0,00% | 9001 | 0 | 0 | ok |
| 100 | 3000 | 33 | 0,10 | 0,00% | 16035 | 0 | 0 | violado |

Parou em **orders-100**: o gerador não criou 1966 de 18000 pedidos.
Nesse degrau, maior CPU: kafka-1 (194%); maior RAM: k6 (1613 MiB); CPU somada no pico: 360% (100% é um núcleo); lag máximo: 27429 (delivery em orders); conexões no Postgres: 23.

| Container | CPU no pico | RAM no pico |
| --- | --- | --- |
| delivery-1 | 70% | 182 MiB |
| grafana-1 | 5% | 155 MiB |
| k6 | 95% | 1613 MiB |
| kafka-1 | 194% | 878 MiB |
| order-1 | 43% | 89 MiB |
| payment-1 | 28% | 18 MiB |
| postgres-1 | 115% | 275 MiB |
| prometheus-1 | 10% | 91 MiB |
| realtime-1 | 19% | 365 MiB |
| redis-1 | 14% | 12 MiB |
| restaurant-1 | 23% | 11 MiB |
| simulator-1 | 23% | 138 MiB |
| tempo-1 | 11% | 33 MiB |

## Degraus de entregadores

| Pedidos/s | Entregadores | p95 pedido (ms) | p99 ping (s) | Erros | Entregues | Cancelados | Sem estado final | Limites |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 3 | 100 | 5 | 0,10 | 0,00% | 541 | 0 | 0 | ok |
| 3 | 500 | 6 | 0,10 | 0,00% | 540 | 0 | 0 | ok |
| 3 | 1000 | 6 | 0,10 | 0,00% | 541 | 0 | 0 | ok |
| 3 | 2500 | 5 | 0,10 | 0,00% | 540 | 0 | 0 | ok |
| 3 | 5000 | 6 | 0,10 | 0,00% | 541 | 0 | 0 | ok |

Nenhum limite violado até **drivers-5000**.
Nesse degrau, maior CPU: kafka-1 (196%); maior RAM: kafka-1 (667 MiB); CPU somada no pico: 306% (100% é um núcleo); lag máximo: 6 (delivery em orders); conexões no Postgres: 20.

| Container | CPU no pico | RAM no pico |
| --- | --- | --- |
| delivery-1 | 45% | 256 MiB |
| grafana-1 | 5% | 164 MiB |
| k6 | 5% | 50 MiB |
| kafka-1 | 196% | 667 MiB |
| order-1 | 10% | 34 MiB |
| payment-1 | 3% | 29 MiB |
| postgres-1 | 15% | 125 MiB |
| prometheus-1 | 11% | 93 MiB |
| realtime-1 | 7% | 34 MiB |
| redis-1 | 15% | 13 MiB |
| restaurant-1 | 3% | 19 MiB |
| simulator-1 | 30% | 152 MiB |
| tempo-1 | 12% | 30 MiB |

## Cluster do autor

Preenchido pelo autor depois de rodar no EKS (docs/M4.md, tarefa 10).
