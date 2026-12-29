# Service mesh: o custo do Istio ambient

**Recomendação: deixar o Istio fora**, como o PRD propõe. O único ganho hoje é o mTLS entre pods, e ele custou mais que o dobro do p95 do pedido e mais de meio núcleo de CPU, nas duas execuções. Vale medir de novo no EKS se cifrar o tráfego interno virar requisito. A decisão é do autor (ADR "Istio dentro ou fora").

## Como foi medido

`make mesh` sobe o kind, mede sem e com a malha (duas vezes cada, alternando) e testa o modo estrito. Os pods são recriados a cada troca.

| | |
| --- | --- |
| Data | 29/12/2026 |
| Onde | Workflow Mesh do CI, kind de um nó, 4 CPUs |
| Execuções | [1](https://github.com/samuka7abr/larica/actions/runs/52481624440/job/162357351405), no commit `1027141`; [2](https://github.com/samuka7abr/larica/actions/runs/52486149422/job/162372532534), no `ded332c`, já com a `main` do M4/7 |
| Istio | 1.32.2, modo ambient, charts de `oci://ghcr.io/istio/release/charts` |
| Carga | 10 pedidos/s por 2 minutos (k6 pelo Envoy Gateway), mais os 200 entregadores do simulador a 1 ping/s |

Os números são **só uma referência**: tudo divide a mesma máquina, e não provam nada sobre o EKS.

## Latência

| p95 de `POST /orders` (ms) | Execução 1 | Execução 2 |
| --- | --- | --- |
| Sem malha, rodada 1 | 15,1 | 16,6 |
| Com malha, rodada 1 | 41,4 | 55,0 |
| Sem malha, rodada 2 | 17,5 | 30,0 |
| Com malha, rodada 2 | 41,1 | 63,6 |

Em todas as rodadas os cerca de 1.200 pedidos chegaram a `delivered`, e nenhum limite foi violado. A malha somou de 25 a 40 ms ao p95, abaixo do limite de 300 ms. A máquina sozinha variou 2 ms em uma execução e 13 ms na outra, então o tamanho exato do custo é incerto, mas a direção não.

## Recursos

Média de CPU e pico de RAM durante a carga, nas quatro rodadas com malha.

| Componente | CPU | RAM | Requests padrão do chart |
| --- | --- | --- | --- |
| `ztunnel` (um por nó) | 622m a 705m | 22 a 23 MiB | 200m, 512 MiB |
| `istiod` | 2m | 47 a 51 MiB | 500m, 2 GiB |
| `istio-cni` (um por nó) | menos de 1m | 23 a 25 MiB | 100m, 100 MiB |

O `ztunnel` cifra todo o tráfego entre pods, inclusive Postgres, Kafka, Redis e os pings, e por isso gasta CPU mesmo com poucos pedidos. A RAM usada é pequena, mas os requests padrão reservam bem mais, o que pesa em nós pequenos.

## O que foi provado

- Com os três namespaces na malha, os pods capturados pelo `ztunnel` incluem Postgres e Kafka, e o pedido chega a `delivered`
- Com `PeerAuthentication` em `STRICT`, um pod fora da malha não chega ao Order; sem ela, chega

## O que ligar a malha exige

- Entram na malha `larica`, `strimzi` (o operador fala com os brokers) e `envoy-gateway-system` (a entrada)
- A política de rede do Strimzi libera os brokers porta por porta, e na malha tudo chega pela 15008. `deploy/mesh/networkpolicy.yaml` abre essa porta. Não foi testado sem ela
- Em `STRICT`, o que está fora da malha não entra: o Prometheus precisaria entrar também (ou a porta de métricas ficar de fora), e os `NodePort` diretos para o `larica` deixam de servir. Nenhum dos dois foi testado

## Fora do teste

Waypoint, canary e balanceamento de gRPC (`docs/M4.md`), o custo por nó e o `istio-cni` sobre o CNI da AWS.
