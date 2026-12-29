# Teste de carga

Gerado por `make load`. Não edite à mão acima de "Medição em servidor".

Os números saem de uma máquina em que o gerador, o Kafka, o Postgres e os serviços dividem tudo. São **só uma referência** e não provam as metas do PRD num servidor.

| | |
| --- | --- |
| Data | 2026-12-29 |
| Ambiente | Docker Compose |
| Máquina | 4 CPUs, linux/amd64, 16 GiB de RAM |
| Commit | `af49e80` |
| Comando | `make load` |
| Duração de cada degrau | 3m0s |

Limites por degrau: p95 de `POST /orders` abaixo de 300 ms, menos de 1,00% de erro, nenhum pedido sem estado final, no máximo 1,00% dos pedidos não criados pelo gerador, p99 do ping abaixo de 1 s, todos os entregadores conectados e o verificador de invariantes sem violação. O p99 do ping vai até a escrita no SSE e não inclui a rede até o cliente. Ele sai de um histograma cujo primeiro balde é 0,1 s: um valor de 0,10 quer dizer 0,1 s ou menos.

## Degraus de pedidos

| Pedidos/s | Entregadores | p95 pedido (ms) | p99 ping (s) | Erros | Entregues | Cancelados | Sem estado final | Limites |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 10 | 300 | 8 | 0,10 | 0,00% | 1800 | 0 | 0 | ok |
| 25 | 750 | 13 | 0,10 | 0,00% | 4501 | 0 | 0 | ok |
| 50 | 1500 | 24 | 0,10 | 0,00% | 9000 | 0 | 0 | ok |
| 100 | 3000 | 51 | 0,10 | 0,00% | 16136 | 0 | 0 | violado |

Parou em **orders-100**: o gerador não criou 1865 de 18000 pedidos.
Nesse degrau, maior CPU: k6 (121%); maior RAM: k6 (1611 MiB); CPU somada no pico: 364% (100% é um núcleo); lag máximo: 66114 (notification em orders); conexões no Postgres: 53.

| Container | CPU no pico | RAM no pico |
| --- | --- | --- |
| delivery-1 | 47% | 161 MiB |
| grafana-1 | 5% | 155 MiB |
| k6 | 121% | 1611 MiB |
| kafka-1 | 95% | 1015 MiB |
| notification-1 | 39% | 18 MiB |
| order-1 | 42% | 104 MiB |
| payment-1 | 15% | 13 MiB |
| postgres-1 | 120% | 331 MiB |
| prometheus-1 | 9% | 91 MiB |
| realtime-1 | 22% | 373 MiB |
| redis-1 | 15% | 12 MiB |
| restaurant-1 | 26% | 18 MiB |
| simulator-1 | 21% | 142 MiB |
| tempo-1 | 10% | 44 MiB |

## Degraus de entregadores

| Pedidos/s | Entregadores | p95 pedido (ms) | p99 ping (s) | Erros | Entregues | Cancelados | Sem estado final | Limites |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 3 | 100 | 7 | 0,10 | 0,00% | 541 | 0 | 0 | ok |
| 3 | 500 | 7 | 0,10 | 0,00% | 541 | 0 | 0 | ok |
| 3 | 1000 | 7 | 0,10 | 0,00% | 540 | 0 | 0 | ok |
| 3 | 2500 | 7 | 0,10 | 0,00% | 541 | 0 | 0 | ok |
| 3 | 5000 | 7 | 0,10 | 0,00% | 541 | 0 | 0 | ok |

Nenhum limite violado até **drivers-5000**.
Nesse degrau, maior CPU: kafka-1 (194%); maior RAM: kafka-1 (730 MiB); CPU somada no pico: 290% (100% é um núcleo); lag máximo: 7 (restaurant em orders); conexões no Postgres: 29.

| Container | CPU no pico | RAM no pico |
| --- | --- | --- |
| delivery-1 | 38% | 258 MiB |
| grafana-1 | 4% | 157 MiB |
| k6 | 2% | 56 MiB |
| kafka-1 | 194% | 730 MiB |
| notification-1 | 4% | 23 MiB |
| order-1 | 9% | 46 MiB |
| payment-1 | 2% | 30 MiB |
| postgres-1 | 14% | 156 MiB |
| prometheus-1 | 9% | 92 MiB |
| realtime-1 | 6% | 35 MiB |
| redis-1 | 12% | 12 MiB |
| restaurant-1 | 7% | 35 MiB |
| simulator-1 | 28% | 154 MiB |
| tempo-1 | 10% | 29 MiB |

## Medição em servidor

Preenchido pelo autor depois de medir num servidor dedicado.
