# Contrato com a infraestrutura

O que o `larica` precisa que o cluster ofereça e o que ele entrega. É para quem monta o cluster no repositório de infraestrutura. O `larica` é a carga que valida aquele cluster.

Um teste (`make charts`) falha quando um serviço, variável, segredo ou tópico do código ou dos charts não aparece aqui. Ele confere só os nomes: versões, portas e recursos são revisados à mão.

**Ainda falta** (tarefas do [M2](M2.md)):

| Falta | Tarefa | Efeito neste documento |
| --- | --- | --- |
| kind, com Strimzi e Postgres | 4 | Sem RAM e CPU medidas, e nada aqui foi testado em um cluster |
| GitOps com Argo CD | 6 | Sem manifestos de instalação |
| Entrada com Envoy Gateway | 8 | Sem acesso de fora ao Order |

O M3 (Redis, posição dos entregadores, tempo real) está em andamento e ainda não tem chart. Veja [Redis](#redis-m3).

## O que o larica entrega

| Item | Onde está |
| --- | --- |
| Imagens | `ghcr.io/samuka7abr/larica-order`, `ghcr.io/samuka7abr/larica-payment`, `ghcr.io/samuka7abr/larica-restaurant`, `ghcr.io/samuka7abr/larica-delivery` |
| Charts | `charts/order`, `charts/payment`, `charts/restaurant`, `charts/delivery`, sobre a biblioteca `charts/common` |
| Painéis do Grafana | `deploy/dashboards/larica.json` e `deploy/dashboards/traces.json` |
| Manifestos de GitOps | Pendente, veja [GitOps](#gitops-pendente) |

- A tag é o SHA completo do commit na `main`, sem `latest`. Só a `main` publica.
- As imagens são públicas (sem `imagePullSecret`), para `linux/amd64` e `linux/arm64`.
- Os charts não são publicados em registry: são lidos deste repositório (`helm dependency build` resolve a biblioteca).
- `restaurant` e `delivery` ainda são stubs: aceitam e entregam o pedido sozinhos.

## O que o cluster precisa ter

### Kubernetes

| Ponto | Valor |
| --- | --- |
| Versão mínima | 1.30, por causa do `preStop.sleep` do Order (ligado por padrão a partir dela) |
| Validado | Manifestos contra os schemas de 1.29, 1.30, 1.34 e 1.37 (kubeconform). O CI usa 1.37. Schema não prova que roda |
| Permissões na API do Kubernetes | Nenhuma: os pods não montam token de `ServiceAccount` |
| Segurança do pod | `runAsNonRoot`, `seccompProfile: RuntimeDefault`, raiz só de leitura, sem capabilities |
| Volumes | Nenhum para os quatro serviços. Só Kafka e Postgres precisam de disco |
| Namespace | Um para os quatro. Os nomes de `Deployment` e `Secret` são fixos, então cabe uma instalação por namespace |

### CRDs

| CRD | Obrigatória | Para quê |
| --- | --- | --- |
| `PodMonitor` (Prometheus Operator) | Não | Só com `common.podMonitor.enabled=true` |
| Strimzi (`Kafka`, `KafkaNodePool`, `KafkaTopic`) | Não para os charts | O PRD escolheu Strimzi. Entra com as tarefas 4 e 6 |
| External Secrets | Não para os charts | O PRD escolheu para o ambiente na AWS |
| Gateway API e Envoy Gateway | Ainda não | Tarefa 8 |

### Postgres

| Ponto | Valor |
| --- | --- |
| Versão | 17 (a usada no compose e nos testes) |
| Databases | Um por serviço: `order`, `payment`, `restaurant`, `delivery` |
| Usuários | Um por serviço, dono do próprio database. Ele cria tabelas: as migrações rodam quando o serviço sobe |
| Isolamento | `REVOKE ALL ON DATABASE ... FROM PUBLIC` em cada um, e `REVOKE CONNECT` em `postgres` e `template1`. Modelo em `compose/postgres/init.sh` |
| Extensões e superusuário | Nenhum |
| Conexões por pod | Até `max(4, CPUs do nó) + 1`; o `payment` usa dois pools (`2 × max(4, CPUs) + 1`). Limite com `?pool_max_conns=N` na URL |
| TLS | Pela URL. `sslmode=require` funciona. `verify-ca` e `verify-full` com CA própria não: o chart não monta o arquivo da CA |

As conexões contam os CPUs do nó, e não o limite do pod. Confira o `max_connections` antes de aumentar réplicas ou o tamanho dos nós.

### Kafka

| Ponto | Valor |
| --- | --- |
| Versão | 4.1.0 (a usada no compose e nos testes) |
| Acesso | **Sem TLS e sem autenticação.** O cliente não tem como configurar nenhum dos dois: o cluster precisa de um listener `PLAINTEXT` interno |
| Endereço | `common.kafka.brokers` (`host:porta`, separados por vírgula), obrigatório |
| Criação automática de tópicos | Desligada (`auto.create.topics.enable=false`) |
| Quem cria os tópicos | A infraestrutura (ou o GitOps). Os serviços nunca criam |
| Grupos de consumo | `order`, `payment`, `restaurant`, `delivery` |
| Brokers | Um, fora dos testes de carga (PRD) |

| Tópico | Produtor | Consumidor |
| --- | --- | --- |
| `orders` | order | payment, restaurant, delivery |
| `payments` | payment | order |
| `restaurants` | restaurant | order |
| `deliveries` | delivery | order |
| `orders.payment.dlq` | payment | ninguém (DLQ) |
| `orders.restaurant.dlq` | restaurant | ninguém (DLQ) |
| `orders.delivery.dlq` | delivery | ninguém (DLQ) |
| `payments.order.dlq` | order | ninguém (DLQ) |
| `restaurants.order.dlq` | order | ninguém (DLQ) |
| `deliveries.order.dlq` | order | ninguém (DLQ) |

- **Partições:** 3 em todos, o que dá no máximo 3 réplicas úteis por serviço consumidor. A chave é o `order_id`: aumentar partições com o sistema no ar quebra a ordem por pedido.
- **Replicação:** 1 no compose. Com 3 brokers, use 3 e `min.insync.replicas=2`; o produtor já espera todas as réplicas em sincronia.
- **Retenção:** o projeto não define, e vale o padrão do broker (7 dias). Para o M3 precisa ser maior que 24 horas.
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
| Métricas próprias | `larica_consumer_lag`, `larica_dead_letters_total`, `larica_order_transitions_total`, `larica_saga_duration_seconds`, `larica_order_oldest_seconds` |
| Painéis | Esperam fontes de dados do Grafana com uid `prometheus` e `tempo` (modelo em `compose/grafana/datasources.yml`) |

Cada réplica informa o lag do grupo inteiro: agregue com `max`, não com `sum`.

### Entrada (pendente)

A tarefa 8 traz o Envoy Gateway. O que já vale:

- Só o Order tem API: `Service` `order`, porta 8080 (`POST /orders`, `GET /orders/{id}`, `POST /orders/{id}/cancel`).
- Essa porta também responde `/healthz`; a rota de fora não deve expô-lo, nem a porta 9100.
- O Order já valida o token sozinho: HS256 com `JWT_SECRET`, `iss` = `larica-dev`, `aud` = `larica`, com `sub` e `exp`.

Como o gateway recebe a chave e quais rotas ele cria será escrito na tarefa 8.

### Redis (M3)

Nenhum chart usa Redis hoje. Quando o M3 chegar ([M3](M3.md)), o cluster vai precisar de:

| Ponto | Valor |
| --- | --- |
| Versão | 8.12 (a do compose) |
| Modo | Uma instância, **sem modo cluster** (um script usa chaves que não declara) |
| Persistência | Nenhuma. Só guarda a última posição, que pode ser perdida |
| Autenticação | Com senha |

Os nomes das variáveis e do segredo entram junto com o chart.

## Segredos

Os charts não criam `Secret`: eles precisam existir antes, no mesmo namespace. Quem cria é a plataforma (no EKS, o PRD prevê AWS Secrets Manager com External Secrets). Nenhum valor vai para o Git.

| `Secret` | Chave | Formato |
| --- | --- | --- |
| `order` | `DATABASE_URL` | `postgres://order:<senha>@<host>:5432/order?sslmode=...` |
| `order` | `JWT_SECRET` | Texto aleatório com 32 bytes ou mais |
| `payment` | `DATABASE_URL` | Como acima, com usuário e database `payment` |
| `restaurant` | `DATABASE_URL` | Idem, `restaurant` |
| `delivery` | `DATABASE_URL` | Idem, `delivery` |

- A senha na URL precisa estar codificada para URL (hexadecimal dispensa isso).
- Nome e chave mudam em `common.secrets.<VARIAVEL>.name` e `.key`.
- Trocar um segredo exige reiniciar o pod: ele é lido só na partida.

## Por serviço

### Portas e probes

| Serviço | Portas | `Service` |
| --- | --- | --- |
| `order` | 8080 (`http`), 9100 (`metrics`) | `order:8080` |
| `payment` | 9100 | nenhum |
| `restaurant` | 9100 | nenhum |
| `delivery` | 9100 | nenhum |

Liveness em `/healthz` e readiness em `/readyz`, ambos na porta 9100. Nenhum dos dois olha Postgres, Kafka ou coletor.

### Variáveis de ambiente

"Valor" é o caminho nos valores do Helm.

| Variável | Serviços | Padrão no chart | Valor |
| --- | --- | --- | --- |
| `KAFKA_BROKERS` | todos | obrigatório | `common.kafka.brokers` |
| `DATABASE_URL` | todos | `Secret` | `common.secrets.DATABASE_URL` |
| `METRICS_ADDR` | todos | `:9100` | fixo |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | todos | vazio | `common.tracing.endpoint` |
| `HTTP_ADDR` | order | `:8080` | `common.api.enabled` |
| `JWT_SECRET` | order | `Secret` | `common.secrets.JWT_SECRET` |
| `PAYMENT_TIMEOUT` | order | `2m` | `common.env.PAYMENT_TIMEOUT` |
| `RESTAURANT_TIMEOUT` | order | `5m` | `common.env.RESTAURANT_TIMEOUT` |
| `DELIVERY_TIMEOUT` | order | `10m` | `common.env.DELIVERY_TIMEOUT` |
| `PAYMENT_DECLINE_RATE` | payment | `0` | `common.env.PAYMENT_DECLINE_RATE` |
| `PAYMENT_ERROR_RATE` | payment | `0` | `common.env.PAYMENT_ERROR_RATE` |
| `PAYMENT_LATENCY` | payment | `0s` | `common.env.PAYMENT_LATENCY` |
| `RESTAURANT_REJECT_RATE` | restaurant | `0` | `common.env.RESTAURANT_REJECT_RATE` |
| `DELIVERY_FAILURE_RATE` | delivery | `0` | `common.env.DELIVERY_FAILURE_RATE` |

Outros valores: `common.image.tag` (obrigatório), `common.image.repository`, `common.replicas` (1), `common.resources`, `common.podMonitor.enabled` (desligado). Valor com nome errado faz o Helm recusar. Um mesmo arquivo de valores serve para os quatro charts.

### Recursos

Iguais nos quatro. São um chute inicial, a corrigir com a medição do kind.

| | CPU | RAM |
| --- | --- | --- |
| Request | 50m | 64Mi |
| Limite | 500m | 128Mi |

### Quando uma dependência cai

| Fora do ar | O que acontece |
| --- | --- |
| Postgres, na partida | O processo termina com erro e o Kubernetes o reinicia até o banco voltar |
| Postgres, com o serviço no ar | O pod continua `Ready`. A API do Order responde 500. Consumo e relay repetem com espera; nada vai para a DLQ por isso |
| Kafka | Os serviços sobem e ficam `Ready`. O Order continua aceitando pedidos: os eventos esperam no banco (outbox) e saem quando o Kafka volta |
| Um tópico não existe | Quem publica ou consome nele só registra aviso e tenta de novo. O pedido não avança |
| Coletor de traces | Nada. Os spans são descartados |
| Prometheus | Nada |
| Payment, Restaurant ou Delivery | As mensagens esperam no Kafka. O Order cancela ou estorna o pedido que passar do prazo |
| Order | A API para, e as respostas dos outros esperam no Kafka até ele voltar |

O prazo do pedido corre mesmo com o Kafka fora: uma queda mais longa que os prazos cancela pedidos.

### Parada e réplicas

- `terminationGracePeriodSeconds: 30` em todos.
- O Order espera 5 s (`preStop`), termina as requisições em até 10 s e envia os últimos spans em até 3 s.
- Os outros interrompem o consumo, confirmam o que já foi aplicado (até 5 s) e enviam os spans.
- Pode ter mais de uma réplica: um advisory lock deixa um relay ativo por serviço. Não há HPA, `PodDisruptionBudget` nem regra de espalhamento.

## Rede

Os serviços não se chamam entre si: só falam com Postgres, Kafka e o coletor.

| De | Para | Porta |
| --- | --- | --- |
| Gateway (tarefa 8) | `order` | 8080 |
| Prometheus | os quatro serviços | 9100 |
| Kubelet (probes) | os quatro serviços | 9100 |
| Os quatro serviços | Postgres | 5432 |
| Os quatro serviços | Kafka, todos os brokers | a do listener (9092 no usual) |
| Os quatro serviços | Coletor OTLP | 4318 |
| Os quatro serviços | DNS do cluster | 53 (UDP e TCP) |

Nada sai para a internet. Só os nós precisam alcançar o `ghcr.io`.

## Ordem de instalação

1. Operadores e CRDs que forem usados (Strimzi, Prometheus Operator, External Secrets).
2. Namespace.
3. Postgres: databases e usuários.
4. Kafka e os tópicos.
5. Observabilidade: coletor, Prometheus, Grafana com as fontes e os painéis. Pode vir depois.
6. `Secret` de cada serviço.
7. Os quatro charts, em qualquer ordem.
8. Entrada (tarefa 8).

## Como saber que funciona

Marcado com **rodado** o que foi executado neste repositório, sem cluster.

| Passo | Comando | Esperado |
| --- | --- | --- |
| Charts válidos (**rodado**) | `make charts` | Lint, schemas e testes passam |
| Renderizar um chart (**rodado**) | `helm template order charts/order --set common.kafka.brokers=kafka:9092 --set common.image.tag=<sha>` | `Service` e `Deployment` |
| Imagem existe, com as duas arquiteturas (não rodado; conferido pela API do registry) | `docker buildx imagetools inspect ghcr.io/samuka7abr/larica-order:<sha>` | `linux/amd64` e `linux/arm64` |
| Tópicos (não rodado) | `kafka-topics.sh --bootstrap-server <broker> --list` | Os 10 da tabela |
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

O esperado é `202` e, em poucos segundos, o status `delivered`. Depois, o pedido aparece nos painéis `/d/larica` e `/d/larica-traces`.

## O que fica com a plataforma

O `larica` não faz nada disto e espera que exista:

| Assunto | Observação |
| --- | --- |
| Backup e restauração do Postgres | A verdade dos pedidos e pagamentos está só ali |
| Limpeza de `outbox` e `processed_events` | As duas crescem sem parar; o projeto ainda não limpa |
| TLS e certificados | Os serviços falam HTTP puro |
| DNS e endereço público | Entra com a tarefa 8 |
| Alertas e retenção de métricas, logs e traces | Os logs saem em JSON no `stdout` |
| Tamanho e quantidade de nós | Depende da medição abaixo |
| Custo e alerta de orçamento | No repositório de infraestrutura |

## Consumo medido no kind

**Lacuna:** a medição é da tarefa 4, ainda em andamento. Sem RAM e CPU medidas de cada componente, não há base para escolher os nós.

## GitOps (pendente)

A tarefa 6 traz os manifestos do Argo CD em `deploy/`. Falta escrever aqui: o que aplicar primeiro, quais valores mudam por ambiente e o que o repositório de infraestrutura precisa instalar antes.
