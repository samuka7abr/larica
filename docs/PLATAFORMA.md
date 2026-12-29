# O que o larica precisa do cluster

Por enquanto, só o consumo medido. O restante (banco, segredos, armazenamento, entrada e permissões) entra na tarefa 7 do [M2](M2.md).

## Consumo medido no kind

Uma réplica de cada componente e um broker, com 2.000 pedidos criados em sequência, cerca de 75 por segundo, até todos chegarem ao fim, no runner do GitHub Actions.

| Container | CPU parado | CPU pico | RAM parado | RAM pico | Request | Limite |
| --- | --- | --- | --- | --- | --- | --- |
| order | 4m | 362m | 12Mi | 21Mi | 50m, 32Mi | 1, 128Mi |
| payment | 4m | 223m | 7Mi | 12Mi | 50m, 32Mi | 1, 128Mi |
| restaurant | 4m | 189m | 7Mi | 21Mi | 50m, 32Mi | 1, 128Mi |
| delivery | 4m | 212m | 7Mi | 12Mi | 50m, 32Mi | 1, 128Mi |
| kafka | 28m | 427m | 390Mi | 450Mi | 200m, 1Gi | 1, 1Gi |
| topic-operator | 11m | 5m | 151Mi | 151Mi | 50m, 256Mi | 500m, 256Mi |
| strimzi-cluster-operator | 5m | 803m | 236Mi | 238Mi | 200m, 384Mi | 1, 384Mi |
| postgres | 25m | 991m | 70Mi | 110Mi | 100m, 128Mi | 1, 256Mi |

- **Como foi medido:** `make kind-e2e` lê `crictl stats` no nó a cada 2 segundos. A RAM é o *working set*, o valor que o Kubernetes compara com o limite. Um pico mais curto que 2 segundos pode não aparecer.
- **O teste falha** se algum container do namespace `larica` passar de 80% do limite de RAM ou reiniciar.
- **Gargalo:** o Postgres chegou ao limite de 1 CPU. No kind ele divide a máquina com todo o resto.
- **Kafka:** o heap é de 512 MiB e só enche com mais carga, por isso o pedido é o dobro do que foi medido.
- **Ficaram de fora:** Prometheus, Grafana, Tempo e Argo CD, que entram na tarefa 6, e os componentes do próprio Kubernetes.
