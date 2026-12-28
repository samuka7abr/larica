# PRD: larica, plataforma de food delivery

27 de dez. de 2026 · @Samuel

## Resumo

Plataforma de food delivery em Go, com microserviços orientados a eventos: restaurantes publicam cardápios, clientes pedem e entregadores entregam com localização em tempo real.

O produto é o pretexto. O objetivo é um projeto de portfólio que mostre decisões de arquitetura de software e de infraestrutura funcionando sob carga e sob falha. O deploy é por GitOps, com Argo CD e Helm.

O Terraform fica em outro repositório, que cria a infraestrutura na AWS. O `larica` é o caso que valida aquela infraestrutura: uma aplicação de microsserviços de verdade para rodar nela.

O maior risco é o escopo. Por isso o projeto é dividido em cinco marcos, e a partir do segundo o repositório já pode ser fixado no GitHub.

## Objetivos e escopo

O projeto deu certo se alguém de fora abre o repositório, entende as decisões e consegue ver o sistema se recuperar de uma falha.

| Objetivo | Como medir |
| --- | --- |
| Mostrar arquitetura orientada a eventos | Saga completa com compensação, coberta por teste de ponta a ponta |
| Entregar por GitOps | Todos os serviços no EKS, com deploy feito só pelo Argo CD |
| Validar a infraestrutura | O `larica` roda no cluster criado pelo repositório de infraestrutura, sem mudança no código |
| Registrar decisões | Um ADR por decisão relevante, com as alternativas descartadas |
| Sustentar a conversa em entrevista | Relatório de carga e postmortem do teste de caos no README |

**Fora de escopo**

- Pagamento real: o Payment usa um provedor simulado, com falhas configuráveis
- Apps móveis nativos: a demo usa uma página web com mapa
- Cupons, avaliações, chat, repasse a restaurantes e cálculo de rota próprio
- Event sourcing: o Postgres de cada serviço guarda o estado atual, e o Kafka transporta os fatos

## Usuários e fluxos principais

Três perfis usam o produto, e um quarto, o avaliador técnico, é o público real do repositório.

| Perfil | O que precisa fazer |
| --- | --- |
| Cliente | Ver cardápio, pedir, pagar e acompanhar status e entregador no mapa |
| Restaurante | Manter o cardápio e aceitar ou recusar pedidos |
| Entregador | Receber uma entrega, enviar localização, confirmar coleta e entrega |
| Avaliador técnico | Subir o sistema com um comando, ler os ADRs e ver traces e métricas |

**Fluxo principal**

1. O cliente envia o pedido e recebe `202 Accepted` com o status `pending_payment`.
2. O pagamento é aprovado e o restaurante recebe o pedido.
3. O restaurante aceita e o sistema procura o entregador disponível mais próximo.
4. O entregador confirma a coleta e o cliente passa a ver a posição dele no mapa.
5. A 200 m do destino, o cliente recebe um único aviso de que o pedido está chegando.
6. O entregador confirma a entrega e a saga termina.

## Requisitos funcionais

São seis serviços em Go. O cardápio fica dentro do Restaurant, porque separar os dois só criaria uma chamada de rede a mais.

### Order

- **ORD-1:** criar pedido com chave de idempotência enviada pelo cliente
- **ORD-2:** guardar nome e preço de cada item no momento da compra, em centavos (`int64`)
- **ORD-3:** orquestrar a saga e recusar transições de estado inválidas
- **ORD-4:** expirar etapas sem resposta e disparar a compensação
- **ORD-5:** permitir cancelamento pelo cliente até o aceite do restaurante

### Payment

- **PAY-1:** aprovar ou recusar a cobrança por um provedor simulado
- **PAY-2:** garantir no máximo uma cobrança e um estorno por pedido
- **PAY-3:** estornar um pagamento aprovado depois que o pedido já foi cancelado

### Restaurant

- **RES-1:** cadastrar restaurante e itens, com disponibilidade por item
- **RES-2:** listar restaurantes e cardápio por HTTP
- **RES-3:** aceitar ou recusar pedidos
- **RES-4:** informar preço e disponibilidade atuais na criação do pedido

### Delivery

- **DEL-1:** atribuir o entregador disponível mais próximo, sem entregar o mesmo a dois pedidos
- **DEL-2:** receber localização por gRPC streaming, a cada 3 a 5 s, e descartar pings fora de ordem ou impossíveis
- **DEL-3:** gravar a última posição no Redis com TTL e publicar a atualização
- **DEL-4:** emitir `delivery.driver_nearby` uma única vez ao entrar no raio de 200 m
- **DEL-5:** registrar coleta e entrega

### Gateway de tempo real

- **RTG-1:** enviar status e localização ao cliente por SSE
- **RTG-2:** enviar a última posição conhecida logo ao conectar
- **RTG-3:** permitir acesso só ao dono do pedido, com localização visível apenas entre coleta e entrega
- **RTG-4:** descartar posições antigas para clientes lentos, sem travar os demais

### Notification

- **NOT-1:** consumir mudanças de status e `delivery.driver_nearby`
- **NOT-2:** registrar a notificação em log ou e-mail de teste, sem repetir a mesma mensagem

### Simulador de entregadores

- **SIM-1:** mover N entregadores por rotas reais do OSRM, para demo e teste de carga

## Saga e eventos

O Order orquestra a saga: publica o próximo comando, espera a resposta e é o único que muda o estado do pedido.

```mermaid
stateDiagram-v2
    [*] --> pending_payment
    pending_payment --> awaiting_restaurant: pagamento aprovado
    awaiting_restaurant --> preparing: restaurante aceita
    preparing --> driver_assigned: entregador atribuído
    driver_assigned --> picked_up: coleta confirmada
    picked_up --> delivered: entrega confirmada
    pending_payment --> cancelled: recusa, prazo ou cancelamento
    awaiting_restaurant --> refunding: recusa, prazo ou cancelamento
    preparing --> refunding: ninguém disponível após tentativas
    refunding --> cancelled: estorno concluído
    delivered --> [*]
    cancelled --> [*]
```

Se uma aprovação chegar depois do cancelamento, o Order pede o estorno e o pedido continua `cancelled`.

Cada tópico tem um só produtor e usa `order_id` como chave, o que mantém em ordem os eventos de cada pedido.

| Tópico | Produtor | Mensagens | Consumidores |
| --- | --- | --- | --- |
| `orders` | Order | `payment.requested`, `payment.refund_requested`, `restaurant.approval_requested`, `delivery.requested`, `order.status_changed` | Payment, Restaurant, Delivery, Notification, gateway de tempo real |
| `payments` | Payment | `payment.approved`, `payment.declined`, `payment.refunded` | Order |
| `restaurants` | Restaurant | `restaurant.accepted`, `restaurant.rejected` | Order |
| `deliveries` | Delivery | `delivery.assigned`, `delivery.failed`, `delivery.picked_up`, `delivery.completed`, `delivery.driver_nearby` | Order, Notification |

Os contratos dos eventos e do gRPC são em Protobuf, validados com `buf` no CI. Todo evento carrega `event_id`, `type`, `version`, `occurred_at`, `order_id` e o contexto de trace.

A localização não passa pelo Kafka. Cada posição substitui a anterior, então perder uma não tem efeito, e o Redis Pub/Sub basta.

## Requisitos não funcionais

Os números abaixo são metas iniciais, a calibrar com a primeira medição real.

| Requisito | Meta | Como provar |
| --- | --- | --- |
| Latência para criar pedido | p95 abaixo de 300 ms | k6 |
| Latência do ping do entregador até o cliente | p99 abaixo de 1 s | Simulador + Prometheus |
| Entregadores simultâneos | 5.000 | Simulador no EKS |
| Cobranças duplicadas | Zero | Teste que reentrega mensagens |
| Recuperação com o Payment fora por 60 s | Nenhum pedido preso após 5 min | Teste de caos |
| Instalar tudo em um cluster vazio | Até 30 min, só com Git | Ensaio cronometrado |

**Confiabilidade**

- Cada serviço grava a mudança e o evento na mesma transação (outbox).
- Todo consumidor é idempotente: guarda o `event_id` na mesma transação da mudança.
- Mensagens que falham repetidamente vão para uma DLQ, sem travar a partição.

**Observabilidade**

- Um trace do OpenTelemetry acompanha o pedido por todos os serviços, inclusive através do Kafka.
- Painéis no Grafana mostram consumer lag, duração da saga, taxa de compensação e mensagens na DLQ.

**Segurança**

- Nenhum segredo em texto puro no Git.
- Cada serviço tem usuário de banco próprio, sem acesso aos outros databases.
- O CI bloqueia mudança incompatível nos contratos e imagem com vulnerabilidade crítica.

## Arquitetura e infraestrutura

Os serviços trocam fatos pelo Kafka e só usam gRPC quando precisam de resposta imediata. Nenhum serviço lê o banco de outro.

```mermaid
flowchart TB
    cliente[Página do cliente] --> api
    rest[Restaurante] --> api
    ent[Entregador ou simulador] --> api
    api["API gateway<br/>valida o JWT e roteia HTTP e gRPC"]
    api --> restaurant["Restaurant<br/>cardápio e aceite"]
    api --> order["Order<br/>saga e status"]
    api --> payment["Payment<br/>cobrança e estorno"]
    api --> delivery["Delivery<br/>atribuição e rastreio"]
    restaurant <--> kafka
    order <--> kafka
    payment <--> kafka
    delivery <--> kafka
    kafka[["Kafka<br/>orders, payments, restaurants, deliveries"]]
    kafka --> notification["Notification<br/>avisos ao cliente"]
    kafka --> rt["Gateway de tempo real<br/>SSE para a página do cliente"]
    delivery -->|localização| redis[("Redis<br/>última posição")]
    redis --> rt
```

O Order consulta preço e disponibilidade no Restaurant por gRPC ao criar o pedido. É a única chamada síncrona entre serviços. O simulador envia a localização ao Delivery por gRPC streaming, e o servidor encerra conexões antigas (MaxConnectionAge) para redistribuí-las entre os pods.

| Camada | Escolha | Motivo |
| --- | --- | --- |
| Linguagem | Go, em monorepo com um módulo | Muito I/O e concorrência; é a língua do ecossistema Kubernetes |
| Acesso a dados | `pgx` e `sqlc` | SQL explícito, com tipos gerados |
| Banco | RDS Postgres, um database e um usuário por serviço | Isolamento lógico sem pagar uma instância por serviço |
| Eventos | Kafka com Strimzi, cliente `franz-go` | Replay e ordem por pedido, sem o custo do MSK |
| Localização | Redis, com `GEOADD`, `GEOSEARCH` e Pub/Sub | Só a última posição importa |
| Deploy | Helm e Argo CD | O Git é a única fonte do que roda no cluster |
| Observabilidade | OpenTelemetry, Prometheus e Grafana | Um trace por pedido, de ponta a ponta |
| Cloud | AWS, com EKS criado em outro repositório | Liga à certificação da AWS em estudo |

**Ambientes**

- **Local:** `docker compose`, para desenvolver.
- **kind:** cluster descartável na máquina e no CI, para validar os charts antes da AWS.
- **EKS:** criado e destruído pelo repositório de infraestrutura, para fazer demo e testar carga.

## Marcos

Um marco só começa quando o anterior cumpre o critério de aceite, e nada de EKS antes de fechar o M1.

| Marco | Entrega | Pronto quando |
| --- | --- | --- |
| M1: núcleo | Order, Payment, Kafka e Postgres no `docker compose`; stubs aceitam e entregam o pedido | Um pagamento recusado termina em `cancelled` sozinho, com teste automatizado |
| M2: cloud | Helm, Argo CD, tracing e dashboards, validados no kind e prontos para o EKS | Um merge na `main` chega ao cluster sem `kubectl`; repositório fixado no GitHub |
| M3: tempo real | Delivery, Redis, gateway de tempo real, simulador e página com mapa | Um cliente vê o entregador andar e recebe um único aviso de chegada |
| M4: carga e caos | Teste de carga, teste de caos e decisão sobre o Istio | Relatório e postmortem publicados, e o ambiente destruído no fim |
| M5: produto completo | Restaurant e Notification no lugar dos stubs | O fluxo principal roda inteiro, sem stub |

## Riscos

| Risco | Resposta |
| --- | --- |
| Escopo grande demais e projeto abandonado | Marcos apresentáveis sozinhos; o M2 já vale como portfólio |
| Custo do EKS esquecido ligado | Ambiente efêmero e alerta de orçamento, ambos no repositório de infraestrutura |
| Kafka e observabilidade encarecem os nós do EKS | Medir a RAM no kind antes do M2; um único broker fora dos testes de carga |
| Código gerado por IA sem domínio do autor | PRs pequenos revisados pelo autor, casos de teste definidos antes do código e ADR escrito à mão |

## Decisões tomadas

| Tema | Decisão |
| --- | --- |
| Nome | `larica` |
| Repositório | Um só, com código, contratos, charts e GitOps. O Terraform fica em outro |
| Autenticação | JWT de teste gerado por comando; sem tela de login |
| Outbox para o Kafka | Relay em Go, com uma instância ativa por serviço para manter a ordem |
| Helm | Um chart por serviço sobre um library chart comum |
| API gateway | Envoy Gateway |
| Segredos | AWS Secrets Manager com External Secrets |
| Permissão dos pods na AWS | EKS Pod Identity, no repositório de infraestrutura |
| CI | GitHub Actions. Publica as imagens no GHCR, sem acesso à AWS |
| Cloud | AWS, com EKS |

## Decisões em aberto

As duas dependem dos números do teste de carga, no M4.

| Decisão | Proposta |
| --- | --- |
| Istio | Fora; entra se mTLS, canary ou balanceamento de gRPC justificarem o custo |
| Tamanho e tipo dos nós | Começar com três nós pequenos e ajustar pela medição |
