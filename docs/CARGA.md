# Teste de carga

Gerado por `make load`. Não edite à mão acima de "Medição em servidor".

Os números saem de uma máquina em que o gerador, o Kafka, o Postgres e os serviços dividem tudo. São **só uma referência** e não provam as metas do PRD num servidor.

| | |
| --- | --- |
| Data | 2026-12-30 |
| Ambiente | Docker Compose |
| Máquina | 22 CPUs, linux/amd64, 31 GiB de RAM |
| Commit | `c4fa129` |
| Comando | `make load -out test/load/results/2026-12-30-compose-run2` |
| Duração de cada degrau | 3m0s |

Limites por degrau: p95 de `POST /orders` abaixo de 300 ms, menos de 1,00% de erro, nenhum pedido sem estado final, no máximo 1,00% dos pedidos não criados pelo gerador, p99 do ping abaixo de 1 s, todos os entregadores conectados e o verificador de invariantes sem violação. O p99 do ping vai até a escrita no SSE e não inclui a rede até o cliente. Ele sai de um histograma cujo primeiro balde é 0,1 s: um valor de 0,10 quer dizer 0,1 s ou menos.

## Degraus de pedidos

| Pedidos/s | Entregadores | p95 pedido (ms) | p99 ping (s) | Erros | Entregues | Cancelados | Sem estado final | Limites |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 10 | 400 | 16 | 0,00 | 0,00% | 1801 | 0 | 0 | ok |
| 25 | 1000 | 19 | 0,00 | 0,00% | 4501 | 0 | 0 | ok |
| 50 | 2000 | 19 | 0,00 | 0,00% | 9001 | 0 | 0 | ok |
| 100 | 4000 | 26 | 0,01 | 0,00% | 18001 | 0 | 0 | ok |

Nenhum limite violado até **orders-100**.
Nesse degrau, maior CPU: postgres-1 (335%); maior RAM: k6 (1336 MiB); CPU somada no pico: 1100% (100% é um núcleo); lag máximo: 1714 (notification em orders); conexões no Postgres: 117.

| Container | CPU no pico | RAM no pico |
| --- | --- | --- |
| delivery-1 | 133% | 199 MiB |
| grafana-1 | 7% | 194 MiB |
| k6 | 45% | 1336 MiB |
| kafka-1 | 290% | 1153 MiB |
| notification-1 | 65% | 23 MiB |
| order-1 | 102% | 104 MiB |
| payment-1 | 23% | 20 MiB |
| postgres-1 | 335% | 456 MiB |
| prometheus-1 | 17% | 58 MiB |
| realtime-1 | 43% | 270 MiB |
| redis-1 | 25% | 12 MiB |
| restaurant-1 | 52% | 21 MiB |
| simulator-1 | 69% | 201 MiB |
| tempo-1 | 16% | 51 MiB |

## Degraus de entregadores

| Pedidos/s | Entregadores | p95 pedido (ms) | p99 ping (s) | Erros | Entregues | Cancelados | Sem estado final | Limites |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 3 | 100 | 15 | 0,00 | 0,00% | 540 | 0 | 0 | ok |
| 3 | 500 | 15 | 0,00 | 0,00% | 540 | 0 | 0 | ok |
| 3 | 1000 | 14 | 0,00 | 0,00% | 541 | 0 | 0 | ok |
| 3 | 2500 | 15 | 0,00 | 0,00% | 540 | 0 | 0 | ok |
| 3 | 5000 | 15 | 0,00 | 0,00% | 540 | 0 | 0 | ok |

Nenhum limite violado até **drivers-5000**.
Nesse degrau, maior CPU: kafka-1 (236%); maior RAM: kafka-1 (937 MiB); CPU somada no pico: 365% (100% é um núcleo); lag máximo: 19 (restaurant em orders); conexões no Postgres: 36.

| Container | CPU no pico | RAM no pico |
| --- | --- | --- |
| delivery-1 | 54% | 229 MiB |
| grafana-1 | 4% | 181 MiB |
| k6 | 2% | 59 MiB |
| kafka-1 | 236% | 937 MiB |
| notification-1 | 8% | 29 MiB |
| order-1 | 11% | 38 MiB |
| payment-1 | 4% | 28 MiB |
| postgres-1 | 26% | 152 MiB |
| prometheus-1 | 12% | 53 MiB |
| realtime-1 | 7% | 25 MiB |
| redis-1 | 12% | 14 MiB |
| restaurant-1 | 9% | 37 MiB |
| simulator-1 | 19% | 171 MiB |
| tempo-1 | 11% | 47 MiB |

## Medição em servidor

Preenchido pelo autor depois de medir num servidor dedicado.
