# Contrato com a infraestrutura

O que o `larica` precisa que o cluster ofereça e o que ele entrega. É para quem monta o cluster no repositório de infraestrutura. O `larica` é a carga que valida aquele cluster.

Um teste (`make charts`) falha quando um serviço, variável, segredo ou tópico do código ou dos charts não aparece aqui. Ele confere só os nomes: versões, portas e recursos são revisados à mão.

O [M3](M3.md) (Redis, posição dos entregadores, tempo real) já tem chart e imagem de todos os serviços. O Envoy dá entrada ao Order, ao Restaurant, ao `realtime` e ao gRPC dos entregadores. Veja [M3](#m3-realtime-simulator-e-redis).

## O que o larica entrega

| Item | Onde está |
| --- | --- |
| Imagens | `ghcr.io/samuka7abr/larica-order`, `ghcr.io/samuka7abr/larica-payment`, `ghcr.io/samuka7abr/larica-restaurant`, `ghcr.io/samuka7abr/larica-delivery`, `ghcr.io/samuka7abr/larica-notification`, `ghcr.io/samuka7abr/larica-realtime`, `ghcr.io/samuka7abr/larica-simulator` |
| Charts | `charts/order`, `charts/payment`, `charts/restaurant`, `charts/delivery`, `charts/notification`, `charts/realtime`, `charts/simulator`, sobre a biblioteca `charts/common` |
| Painéis do Grafana | `deploy/dashboards/larica.json`, `deploy/dashboards/realtime.json` e `deploy/dashboards/traces.json` |
| Cluster local | `deploy/kafka`, `deploy/postgres`, `deploy/strimzi` e `deploy/environments/kind` (`make kind`) |
| Manifestos de GitOps | `deploy/argocd`, com os valores de cada ambiente em `deploy/environments` (veja [GitOps](#gitops)) |

- A tag é o SHA completo do commit na `main`, sem `latest`. Só a `main` publica.
- As imagens são públicas (sem `imagePullSecret`), para `linux/amd64` e `linux/arm64`.
- Os charts não são publicados em registry: são lidos deste repositório (`helm dependency build` resolve a biblioteca).
- `restaurant` responde os pedidos sozinho por padrão nos charts (`RESTAURANT_AUTO_ANSWER`). Desligado, cada pedido espera o aceite pela API dele.
- O `notification` só escreve os avisos no log, com um provedor simulado: não sai e-mail nem push.
- O `delivery` precisa de Redis e de entregadores ligados no gRPC dele (no kind, o `simulator`). Sem entregador, o pedido é estornado.

## O que o cluster precisa ter

### Kubernetes

| Ponto | Valor |
| --- | --- |
| Versão mínima | 1.30, por causa do `preStop.sleep` do Order (ligado por padrão a partir dela) |
| Validado | Manifestos contra os schemas de 1.29, 1.30, 1.34 e 1.37 (kubeconform). O CI usa 1.37. Schema não prova que roda |
| Permissões na API do Kubernetes | Nenhuma: os pods não montam token de `ServiceAccount` |
| Segurança do pod | `runAsNonRoot`, `seccompProfile: RuntimeDefault`, raiz só de leitura, sem capabilities |
| Volumes | Nenhum para os serviços. Só Kafka e Postgres precisam de disco (no kind, 1 GiB cada; o padrão de `deploy/kafka` é 10 GiB) |
| Namespace | Um para todos os serviços. Os nomes de `Deployment` e `Secret` são fixos, então cabe uma instalação por namespace |

### CRDs

| CRD | Obrigatória | Para quê |
| --- | --- | --- |
| `PodMonitor` (Prometheus Operator) | Não | Só com `common.podMonitor.enabled=true` |
| Strimzi (`Kafka`, `KafkaNodePool`, `KafkaTopic`) | Não para os charts | `deploy/kafka` usa. O kind instala o Strimzi 1.4.0 |
| External Secrets | Não para os charts | O GitOps instala a 3.0.0; `deploy/secrets` usa no EKS |
| Gateway API e Envoy Gateway | Não para os charts | `deploy/gateway` usa. O GitOps e o kind instalam o Envoy Gateway 1.10.1, que traz os CRDs |

### Postgres

| Ponto | Valor |
| --- | --- |
| Versão | 17 (a usada no compose e nos testes) |
| Databases | Um por serviço: `order`, `payment`, `restaurant`, `delivery`, `notification` |
| Usuários | Um por serviço, dono do próprio database. Ele cria tabelas: as migrações rodam quando o serviço sobe |
| Isolamento | `REVOKE ALL ON DATABASE ... FROM PUBLIC` em cada um, e `REVOKE CONNECT` em `postgres` e `template1`. Modelo em `deploy/postgres/init.sh` |
| Extensões e superusuário | Nenhum |
| Conexões por pod | Até `max(4, CPUs do nó) + 1`; o `order` usa `max(12, CPUs) + 1`; o `payment` usa dois pools (`2 × max(4, CPUs) + 1`). Limite com `?pool_max_conns=N` na URL |
| TLS | Pela URL. `sslmode=require` funciona. `verify-ca` e `verify-full` com CA própria não: o chart não monta o arquivo da CA |

As conexões contam os CPUs do nó, e não o limite do pod. Confira o `max_connections` antes de aumentar réplicas ou o tamanho dos nós.

### Kafka

| Ponto | Valor |
| --- | --- |
| Versão | 4.1.0 no compose e nos testes; 4.4.0 no Kubernetes (`version` de `deploy/kafka`) |
| Acesso | **Sem TLS e sem autenticação.** O cliente não tem como configurar nenhum dos dois: o cluster precisa de um listener `PLAINTEXT` interno |
| Endereço | `common.kafka.brokers` (`host:porta`, separados por vírgula), obrigatório |
| Criação automática de tópicos | Desligada (`auto.create.topics.enable=false`) |
| Quem cria os tópicos | A infraestrutura (ou o GitOps). Os serviços nunca criam |
| Grupos de consumo | `order`, `payment`, `restaurant`, `delivery`, `notification`. O `realtime` lê sem grupo |
| Brokers | Um, fora dos testes de carga (PRD) |

| Tópico | Produtor | Consumidor |
| --- | --- | --- |
| `orders` | order | payment, restaurant, delivery, notification, realtime |
| `payments` | payment | order |
| `restaurants` | restaurant | order |
| `deliveries` | delivery | order, notification, realtime |
| `orders.payment.dlq` | payment | ninguém (DLQ) |
| `orders.restaurant.dlq` | restaurant | ninguém (DLQ) |
| `orders.delivery.dlq` | delivery | ninguém (DLQ) |
| `orders.notification.dlq` | notification | ninguém (DLQ) |
| `payments.order.dlq` | order | ninguém (DLQ) |
| `restaurants.order.dlq` | order | ninguém (DLQ) |
| `deliveries.order.dlq` | order | ninguém (DLQ) |
| `deliveries.notification.dlq` | notification | ninguém (DLQ) |

- **Partições:** 3 em todos, o que dá no máximo 3 réplicas úteis por serviço consumidor. A chave é o `order_id`: aumentar partições com o sistema no ar quebra a ordem por pedido.
- **Replicação:** 1 no compose. Com 3 brokers, use 3 e `min.insync.replicas=2`; o produtor já espera todas as réplicas em sincronia.
- **Retenção:** o projeto não define, e vale o padrão do broker (7 dias). O `realtime` relê as últimas 24 horas na partida, então precisa ser maior que isso. A retenção de `processed_events` precisa continuar maior que a dos tópicos (veja [Limpeza](#limpeza-do-outbox-e-do-processed_events)).
- **DLQ:** não há reprocessamento. A mensagem fica até a retenção vencer.

### Traces

| Ponto | Valor |
| --- | --- |
| Protocolo | OTLP sobre HTTP (porta usual 4318) |
| Onde configurar | `common.tracing.endpoint`, que vira `OTEL_EXPORTER_OTLP_ENDPOINT`. Vazio não envia |
| Coletor | Qualquer um que receba OTLP. O compose usa Grafana Tempo 3.1.1 |

### Métricas e painéis

| Ponto | Valor |
| --- | --- |
| Endpoint | `/metrics` na porta 9100 (`metrics`) de cada pod. Não está em nenhum `Service` |
| Coleta | `PodMonitor`, ou descoberta de pods. O chart não põe rótulos extras no `PodMonitor`: o Prometheus precisa selecioná-lo mesmo assim |
| Métricas próprias | `larica_consumer_lag`, `larica_dead_letters_total`, `larica_order_transitions_total`, `larica_saga_duration_seconds`, `larica_order_oldest_seconds`, `larica_cleanup_deleted_rows_total`; do tempo real, `larica_location_latency_seconds`, `larica_connected_drivers`, `larica_tracking_clients`, `larica_pings_total`, `larica_assignment_duration_seconds` |
| Painéis | Esperam fontes de dados do Grafana com uid `prometheus` e `tempo` (modelo em `compose/grafana/datasources.yml`) |

Cada réplica informa o lag do grupo inteiro: agregue com `max`, não com `sum`.

### Entrada

`deploy/gateway` põe o Envoy Gateway na frente do Order, do Restaurant, do `realtime` e do Delivery, todos na porta 80.

| Ponto | Valor |
| --- | --- |
| Rotas | `/orders` para o `Service` `order` (`POST /orders`, `GET /orders/{id}`, `POST /orders/{id}/cancel`) e `/restaurants` para o `Service` `restaurant`, ambos na porta 8080. `GET /tracking` (a página) e `GET /tracking/orders/{id}` (SSE) para o `Service` `realtime`, porta 8080. O serviço gRPC `larica.delivery.v1.DriverService` para o `Service` `delivery`, porta 9090. `/healthz`, `/readyz` e `/metrics` não têm rota |
| Token | O gateway exige um JWT HS256 com `iss` = `larica-dev`: `aud` = `larica` em `/orders` e `/tracking/orders`, `larica-restaurant` em `/restaurants` e `larica-driver` no gRPC. `GET /restaurants`, `GET /restaurants/{id}/menu` e a página `/tracking/` são públicos. Cada serviço valida de novo |
| Tempo limite | O SSE (`HTTPRoute` `tracking`, `timeouts.request: 0s`) e o stream dos entregadores (`BackendTrafficPolicy` `delivery`, `requestTimeout: 0s`) não têm limite |
| Chave | `ConfigMap` `larica-jwks`, chave `jwks`: um JWKS com uma chave `oct`, que é o `JWT_SECRET` em base64url. Criado pela plataforma (no kind, `scripts/kind.sh`) |
| `Service` do proxy | `LoadBalancer` no EKS; `NodePort` em `localhost:8080` no kind (`deploy/environments/kind/gateway.yaml`), por HTTP e por gRPC sem TLS |
| TLS e nome público | Da plataforma: o listener é HTTP na porta 80 |

O Envoy Gateway só lê o JWKS de um `ConfigMap`, então a chave fica fora de um `Secret`: quem lê `ConfigMap` no namespace consegue assinar um token de teste. Restrinja esse acesso.

### M3: realtime, simulator e Redis

O `realtime` e o `simulator` têm chart. O Redis no kind é um manifesto simples de `deploy/environments/kind`, com a imagem oficial. O `simulator` é para ambiente de teste e roda com uma só réplica: duas teriam entregadores com o mesmo nome.

| Redis | Valor |
| --- | --- |
| Versão | 8.12 (a do compose) |
| Modo | Uma instância, **sem modo cluster** (um script usa chaves que não declara) |
| Persistência | Nenhuma. Só guarda a última posição de cada entregador, por 60 s |
| Autenticação | Com senha, na URL (`redis://:<senha>@<host>:6379`) |
| RAM | Medida no kind com 2000 pedidos: 6 MiB parado, 7 MiB no pico |

| Variável | Serviço | Padrão no código | Para quê |
| --- | --- | --- | --- |
| `REDIS_URL` | delivery, realtime | obrigatória | Posições. Tem senha: vai em `Secret` |
| `HTTP_ADDR` | realtime | obrigatória | `GET /tracking/orders/{id}` (SSE), a página em `/tracking/` e `/healthz` |
| `KAFKA_BROKERS` | realtime | obrigatória | Lê `orders` e `deliveries` |
| `JWT_SECRET` | realtime, simulator | obrigatória | A mesma chave do Order. Vai em `Secret` |
| `MAP_TILE_URL` | realtime | servidor público de mapas | Fundo do mapa, baixado pelo navegador. Vazia, o mapa fica sem fundo |
| `ORDER_API_URL` | realtime | vazia | Endereço do Order visto pelo navegador. Com as duas vazias, a página só acompanha pedidos |
| `RESTAURANT_API_URL` | realtime | vazia | Endereço do Restaurant visto pelo navegador, para os cardápios |
| `WEB_ORIGIN` | order, restaurant | vazia | Origem da página (`esquema://host[:porta]`). Só ela recebe os cabeçalhos de CORS |
| `DELIVERY_GRPC_ADDR` | simulator | obrigatória | Endereço do gRPC do Delivery |
| `SIM_DRIVERS` | simulator | `10` | Quantos entregadores |
| `SIM_SPEEDUP` | simulator | `1` | Multiplica a velocidade |
| `SIM_PING_INTERVAL` | simulator | `4s` | Intervalo entre posições |
| `SIM_SEED` | simulator | `1` | Semente dos sorteios |

- A entrada expõe `/tracking/` e deixa o SSE passar sem prazo. Veja [Entrada](#entrada).

## Segredos

Os charts não criam `Secret`: eles precisam existir antes, no mesmo namespace. Quem cria é a plataforma (no EKS, o PRD prevê AWS Secrets Manager com External Secrets). Nenhum valor vai para o Git.

| `Secret` | Chave | Formato |
| --- | --- | --- |
| `order` | `DATABASE_URL` | `postgres://order:<senha>@<host>:5432/order?sslmode=...` |
| `order` | `JWT_SECRET` | Texto aleatório com 32 bytes ou mais |
| `payment` | `DATABASE_URL` | Como acima, com usuário e database `payment` |
| `restaurant` | `DATABASE_URL` | Idem, `restaurant` |
| `restaurant` | `JWT_SECRET` | A mesma chave do `order` |
| `delivery` | `DATABASE_URL` | Idem, `delivery` |
| `notification` | `DATABASE_URL` | Idem, `notification` |
| `delivery` | `JWT_SECRET` | A mesma chave do `order` |
| `delivery` | `REDIS_URL` | `redis://:<senha>@<host>:6379` |
| `realtime` | `JWT_SECRET` | A mesma chave do `order` |
| `realtime` | `REDIS_URL` | Como a do `delivery` |
| `simulator` | `JWT_SECRET` | A mesma chave do `order` |
| `grafana-admin` (namespace `monitoring`) | `admin-user`, `admin-password` | Acesso de administrador do Grafana |

- A senha na URL precisa estar codificada para URL (hexadecimal dispensa isso).
- Nome e chave mudam em `common.secrets.<VARIAVEL>.name` e `.key`.
- Trocar um segredo exige reiniciar o pod: ele é lido só na partida.

## Por serviço

### Portas e probes

| Serviço | Portas | `Service` |
| --- | --- | --- |
| `order` | 8080 (`http`), 9100 (`metrics`) | `order:8080` |
| `payment` | 9100 | nenhum |
| `restaurant` | 8080 (`http`), 9090 (`grpc`), 9100 | `restaurant:8080` e `restaurant:9090` |
| `notification` | 9100 | nenhum |
| `delivery` | 9090 (`grpc`), 9100 | `delivery:9090` |
| `realtime` | 8080 (`http`), 9100 | `realtime:8080` |
| `simulator` | 9100 | nenhum |

Liveness em `/healthz` e readiness em `/readyz`, ambos na porta 9100. Nenhum dos dois olha Postgres, Kafka ou coletor.

### Variáveis de ambiente

"Valor" é o caminho nos valores do Helm.

| Variável | Serviços | Padrão no chart | Valor |
| --- | --- | --- | --- |
| `KAFKA_BROKERS` | todos menos o `simulator` | obrigatório | `common.kafka.brokers` |
| `DATABASE_URL` | order, payment, restaurant, delivery, notification | `Secret` | `common.secrets.DATABASE_URL` |
| `METRICS_ADDR` | todos | `:9100` | fixo |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | todos | vazio | `common.tracing.endpoint` |
| `HTTP_ADDR` | order, restaurant, realtime | `:8080` | `common.api.enabled` |
| `JWT_SECRET` | order, restaurant, delivery, realtime, simulator | `Secret` | `common.secrets.JWT_SECRET` |
| `PAYMENT_TIMEOUT` | order | `2m` | `common.env.PAYMENT_TIMEOUT` |
| `RESTAURANT_ADDR` | order | `restaurant:9090` | `common.env.RESTAURANT_ADDR` |
| `RESTAURANT_TIMEOUT` | order | `5m` | `common.env.RESTAURANT_TIMEOUT` |
| `DELIVERY_TIMEOUT` | order | `10m` | `common.env.DELIVERY_TIMEOUT` |
| `PAYMENT_DECLINE_RATE` | payment | `0` | `common.env.PAYMENT_DECLINE_RATE` |
| `PAYMENT_ERROR_RATE` | payment | `0` | `common.env.PAYMENT_ERROR_RATE` |
| `PAYMENT_LATENCY` | payment | `0s` | `common.env.PAYMENT_LATENCY` |
| `RESTAURANT_REJECT_RATE` | restaurant | `0` | `common.env.RESTAURANT_REJECT_RATE` |
| `RESTAURANT_AUTO_ANSWER` | restaurant | `true` (no binário, `false`) | `common.env.RESTAURANT_AUTO_ANSWER` |
| `RESTAURANT_AUTO_DELAY` | restaurant | `0s` | `common.env.RESTAURANT_AUTO_DELAY` |
| `REDIS_URL` | delivery, realtime | `Secret` | `common.secrets.REDIS_URL` |
| `GRPC_ADDR` | delivery, restaurant | `:9090` | `common.env.GRPC_ADDR` (delivery), `common.grpc.enabled` (restaurant) |
| `MAX_DRIVER_SPEED_KMH` | delivery | `150` | `common.env.MAX_DRIVER_SPEED_KMH` |
| `DRIVER_SEARCH_TIMEOUT` | delivery | `2m` | `common.env.DRIVER_SEARCH_TIMEOUT` |
| `PICKUP_TIMEOUT` | delivery | `15m` | `common.env.PICKUP_TIMEOUT` |
| `NOTIFICATION_MAX_AGE` | notification | `1h` | `common.env.NOTIFICATION_MAX_AGE` |
| `NOTIFICATION_ERROR_RATE` | notification | `0` | `common.env.NOTIFICATION_ERROR_RATE` |
| `NOTIFICATION_LATENCY` | notification | `0s` | `common.env.NOTIFICATION_LATENCY` |

Outros valores: `common.image.tag` (obrigatório), `common.image.repository`, `common.replicas` (1), `common.resources`, `common.podMonitor.enabled` (desligado). Valor com nome errado faz o Helm recusar. Um mesmo arquivo de valores serve para todos os charts.

### Recursos

Iguais em todos, escolhidos a partir da [medição do kind](#consumo-medido-no-kind).

| | CPU | RAM |
| --- | --- | --- |
| Request | 50m | 32Mi |
| Limite | 1 | 128Mi |

### Quando uma dependência cai

| Fora do ar | O que acontece |
| --- | --- |
| Postgres, na partida | O processo termina com erro e o Kubernetes o reinicia até o banco voltar |
| Postgres, com o serviço no ar | O pod continua `Ready`. A API do Order responde 500. Consumo e relay repetem com espera; nada vai para a DLQ por isso |
| Kafka | Os serviços sobem e ficam `Ready`. O Order continua aceitando pedidos: os eventos esperam no banco (outbox) e saem quando o Kafka volta |
| Um tópico não existe | Quem publica ou consome nele só registra aviso e tenta de novo. O pedido não avança |
| Coletor de traces | Nada. Os spans são descartados |
| Prometheus | Nada |
| Restaurant | Além disso, o Order não cria pedido: responde 503 `menu_unavailable` |
| Payment, Restaurant ou Delivery | As mensagens esperam no Kafka. O Order cancela ou estorna o pedido que passar do prazo |
| Order | A API para, e as respostas dos outros esperam no Kafka até ele voltar |

O prazo do pedido corre mesmo com o Kafka fora: uma queda mais longa que os prazos cancela pedidos.

### Parada e réplicas

- `terminationGracePeriodSeconds: 30` em todos.
- O Order espera 5 s (`preStop`), termina as requisições em até 10 s e envia os últimos spans em até 3 s.
- Os outros interrompem o consumo, confirmam o que já foi aplicado (até 5 s) e enviam os spans.
- Pode ter mais de uma réplica: um advisory lock deixa um relay ativo por serviço. Com 2 ou mais, o chart cria um `PodDisruptionBudget` (`maxUnavailable: 1`). Os pods têm preferência de espalhamento por nó e zona. Não há HPA.

### Limpeza do `outbox` e do `processed_events`

Cada serviço apaga sozinho, em lotes e a cada minuto, o que já venceu. Não precisa de job externo.

| Variável | Padrão no código | Mínimo | Valor |
| --- | --- | --- | --- |
| `OUTBOX_RETENTION` | `72h` | maior que zero | `common.env.OUTBOX_RETENTION` |
| `PROCESSED_EVENTS_RETENTION` | `336h` (14 dias) | `192h` (8 dias) | `common.env.PROCESSED_EVENTS_RETENTION` |

O mínimo supõe tópicos com 7 dias de retenção: um evento relido depois que o registro foi apagado é aplicado de novo. Se os tópicos guardarem mais, aumente `PROCESSED_EVENTS_RETENTION` junto.

## Rede

Os serviços só falam com Postgres, Kafka e o coletor, com três exceções: o `order` chama o `restaurant` por gRPC (9090), o `simulator` chama o `delivery` por gRPC, e o `delivery` e o `realtime` falam com o Redis (6379).

| De | Para | Porta |
| --- | --- | --- |
| Gateway (Envoy) | `order`, `restaurant` e `realtime` | 8080 |
| Gateway (Envoy) | `delivery` | 9090 |
| `order` | `restaurant` | 9090 |
| Prometheus | todos os serviços | 9100 |
| Kubelet (probes) | todos os serviços | 9100 |
| Os serviços com banco | Postgres | 5432 |
| Os serviços com banco e o `realtime` | Kafka, todos os brokers | a do listener (9092 no usual) |
| Os serviços com banco e o `realtime` | Coletor OTLP | 4318 |
| Os serviços com banco e o `realtime` | DNS do cluster | 53 (UDP e TCP) |

Nada sai para a internet. Só os nós precisam alcançar o `ghcr.io`.

## Ordem de instalação

1. Operadores e CRDs que forem usados (Strimzi, Prometheus Operator, External Secrets).
2. Namespace.
3. Postgres: databases e usuários.
4. Kafka e os tópicos.
5. Observabilidade: coletor, Prometheus, Grafana com as fontes e os painéis. Pode vir depois.
6. `Secret` de cada serviço.
7. Os charts, em qualquer ordem.
8. Entrada: `ConfigMap` `larica-jwks`, Envoy Gateway e `deploy/gateway`.

## Como saber que funciona

Marcado com **rodado** o que foi executado neste repositório, sem cluster.

| Passo | Comando | Esperado |
| --- | --- | --- |
| Charts válidos (**rodado**) | `make charts` | Lint, schemas e testes passam |
| Renderizar um chart (**rodado**) | `helm template order charts/order --set common.kafka.brokers=kafka:9092 --set common.image.tag=<sha>` | `Service` e `Deployment` |
| Imagem existe, com as duas arquiteturas (não rodado; conferido pela API do registry) | `docker buildx imagetools inspect ghcr.io/samuka7abr/larica-order:<sha>` | `linux/amd64` e `linux/arm64` |
| Tópicos (não rodado) | `kafka-topics.sh --bootstrap-server <broker> --list` | Os 12 da tabela |
| Pods prontos (não rodado) | `kubectl -n <ns> get pods` | 4 `Running` e `Ready` |
| Saúde e métricas (não rodado) | `kubectl -n <ns> port-forward deploy/order 9100` e `curl localhost:9100/metrics` | Métricas `larica_*` |
| API (não rodado) | `kubectl -n <ns> port-forward svc/order 8080` | Porta local aberta |

Para o teste de um pedido, com o `port-forward` da API e o mesmo `JWT_SECRET` do cluster na variável de ambiente (o `go run` foi **rodado**; o `curl`, não):

```sh
TOKEN=$(go run ./cmd/token)
curl -i localhost:8080/orders \
  -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: $(uuidgen)" \
  -d '{"restaurant_id":"burger-house","items":[{"menu_item_id":"classic-burger","quantity":2}],
       "dropoff":{"address":"Rua Augusta, 100","latitude":-23.55,"longitude":-46.66}}'
curl localhost:8080/orders/<id> -H "Authorization: Bearer $TOKEN"
```

O esperado é `202` e, em poucos segundos, o status `delivered`. Depois, o pedido aparece nos painéis `/d/larica`, `/d/larica-realtime` e `/d/larica-traces`.

## O que fica com a plataforma

O `larica` não faz nada disto e espera que exista:

| Assunto | Observação |
| --- | --- |
| Backup e restauração do Postgres | A verdade dos pedidos e pagamentos está só ali |
| TLS e certificados | Os serviços falam HTTP puro |
| DNS e endereço público | Apontam para o `Service` `LoadBalancer` do gateway |
| Alertas e retenção de métricas, logs e traces | Os logs saem em JSON no `stdout` |
| Tamanho e quantidade de nós | Parta da medição abaixo, somando observabilidade e Argo CD, que não foram medidos |
| Custo e alerta de orçamento | No repositório de infraestrutura |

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

## GitOps

O Argo CD instala o resto a partir deste repositório, na `main`: Strimzi, External Secrets, Envoy Gateway, Prometheus, Grafana, Tempo, o Kafka com os tópicos, a entrada, os painéis e os sete serviços. A versão dos serviços é o SHA em `deploy/environments/image.yaml`, escrito pelo CI depois de publicar as imagens.

No EKS, antes de aplicar, a infraestrutura precisa ter:

| Item | Detalhe |
| --- | --- |
| Argo CD | Só ele é instalado à mão. No kind, chart `argo-cd` 10.20.14 |
| Postgres | Como na seção [Postgres](#postgres) |
| Redis | Como na seção do [M3](#m3-realtime-simulator-e-redis) |
| `ClusterSecretStore` | Nome `aws-secrets-manager`, com acesso ao AWS Secrets Manager |
| `ConfigMap` `larica-jwks` | Como na seção [Entrada](#entrada) |
| Segredos no Secrets Manager | Um por `Secret` da tabela de [Segredos](#segredos), com o nome `larica/<Secret>` e um JSON com as chaves |
| `StorageClass` padrão | Para o disco do Kafka |

Depois: `kubectl apply -n argocd -f deploy/environments/eks/root.yaml`.

| O que muda por ambiente | Onde |
| --- | --- |
| Aplicações ligadas | `deploy/environments/<ambiente>/gitops.yaml`: o kind liga `postgres` e `redis`; o EKS liga `secrets` |
| Valores de um serviço | `services.files` no mesmo arquivo |
| Nome do store e prefixo dos segredos | `deploy/secrets/values.yaml` |

- **Ordem:** não há. Cada aplicação repete até o que ela precisa existir.
- **Mudança manual:** o Argo CD desfaz (`selfHeal` e `prune`).
- **Versão nova:** o CI publica as imagens do commit na `main` e grava a tag em `deploy/environments/image.yaml` (`scripts/release.sh`); o Argo CD lê o Git e troca os pods. No kind, o job `gitops` faz um merge num repositório de teste e espera os pods na versão nova.
- **Medido no kind (CI):** 112 s de um cluster vazio, com o Argo CD já instalado, até todas as aplicações saudáveis.
- **kind:** `make gitops-e2e` cria os `Secret` a partir do `.env`, inclusive o `postgres` (`POSTGRES_PASSWORD` e `<SERVIÇO>_DB_PASSWORD`), no papel do gerenciador de segredos.
