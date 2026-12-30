# Arquitetura

Como o sistema funciona hoje. O porquê de cada escolha está nos [ADRs](adr/), e o que o produto precisa fazer está no [PRD](PRD.md).

## Serviços

| Serviço | Responsabilidade | Entra por | Dados |
| --- | --- | --- | --- |
| `order` | Saga, estado do pedido, prazos e compensação | HTTP `:8080`, tópicos `payments`, `restaurants`, `deliveries` | database `order` |
| `payment` | No máximo uma cobrança e um estorno por pedido, em um provedor simulado | tópico `orders` | database `payment` |
| `restaurant` | Cardápio, cotação de preço e resposta a cada pedido | HTTP `:8081`, gRPC `:9090`, tópico `orders` | database `restaurant` |
| `delivery` | Atribuição do entregador mais próximo, posições, coleta e entrega | gRPC `:9090`, tópico `orders` | database `delivery`, Redis |
| `notification` | Um aviso de cada tipo por pedido, em um provedor simulado (log) | tópicos `orders`, `deliveries` | database `notification` |
| `realtime` | Status e posição por SSE, e a página do cliente | HTTP `:8082`, tópicos `orders`, `deliveries` | memória, Redis |
| `simulator` | Entregadores que andam por rotas gravadas | cliente gRPC do `delivery` | nenhum |

Cada processo expõe `/metrics`, `/healthz` e `/readyz` em uma porta separada (`METRICS_ADDR`, `:9100`). Liveness e readiness não consultam Postgres nem Kafka.

O código compartilhado fica em `internal/platform/`: outbox, consumidor, leitor sem grupo, clientes de Postgres, Kafka, Redis e gRPC, JWT, telemetria, CORS e o ciclo de vida do processo.

## Saga

O diagrama de estados está no [PRD](PRD.md#saga-e-eventos), e um teste confere a matriz inteira de transições.

| Tópico | Produtor | Consumidores |
| --- | --- | --- |
| `orders` | `order` | `payment`, `restaurant`, `delivery`, `notification`, `realtime` |
| `payments` | `payment` | `order` |
| `restaurants` | `restaurant` | `order` |
| `deliveries` | `delivery` | `order`, `notification`, `realtime` |

A chave é sempre o `order_id`. A DLQ de um grupo se chama `<tópico>.<serviço>.dlq`. Os tópicos são criados a partir de [`compose/kafka/topics.txt`](../compose/kafka/topics.txt).

Os contratos ficam em [`proto/`](../proto/), e o CI recusa mudança incompatível. Todo evento leva `event_id`, `type`, `version`, `occurred_at`, `order_id` e o contexto de trace.

## Prazos

| Estado | Quem garante que o pedido anda |
| --- | --- |
| `pending_payment` | `PAYMENT_TIMEOUT` (2 min) no Order |
| `awaiting_restaurant` | `RESTAURANT_TIMEOUT` (5 min) no Order |
| `preparing` | `DRIVER_SEARCH_TIMEOUT` (2 min) no Delivery. Com ele fora, `DELIVERY_TIMEOUT` (10 min) no Order |
| `driver_assigned` | `PICKUP_TIMEOUT` (15 min): o Delivery troca o entregador. O estado não volta atrás |
| `picked_up` | Ninguém: a comida está com o entregador |
| `refunding` | O comando fica no Kafka até o Payment voltar |

`larica_order_oldest_seconds{status}` mostra a idade do pedido parado há mais tempo em cada estado não final.

## Corridas

| Situação | Quem decide |
| --- | --- |
| Entregador atribuído quando o Order expira | A trava da linha do pedido. Se o prazo vence, o Order ignora a atribuição, e o Delivery cancela a entrega ao ler `REFUNDING` |
| Coleta quando a entrega é cancelada ou trocada | A trava da entrega. Quem perde recebe `FAILED_PRECONDITION` |
| Aceite do restaurante no limite do prazo | Se o Order já o vê como atrasado, ignora e estorna |
| Cancelamento antes de o restaurante ler o pedido | O aceite sai, o Order ignora, e o pedido a responder vira `cancelled` |
| Restaurante fora do ar | Não se cria pedido (`503`). Os já pagos esperam no Kafka até o prazo |

## Entrega

A verdade fica no Postgres do Delivery, e o Redis é só um índice de posições.

- `deliveries`: uma linha por pedido, com o estado `searching`, `assigned`, `picked_up`, `completed`, `failed` ou `cancelled`.
- `busy_drivers`: `driver_id` é a chave. Atribuir é inserir aqui na mesma transação que muda a entrega e grava o evento.
- O laço de busca reserva uma entrega com `FOR UPDATE SKIP LOCKED`, solta a transação, pede ao Redis os mais próximos e abre outra transação para atribuir.

| Chave no Redis | Conteúdo |
| --- | --- |
| `driver:{driver_id}` | Última posição, TTL de 60 s |
| `drivers:available` | Índice geográfico de quem está livre |
| `location:{order_id}` | Posição entre a coleta e a entrega, também publicada no canal de mesmo nome |

Um ping fora de ordem, mais de 5 s adiantado, mais de 30 s atrasado ou acima de `MAX_DRIVER_SPEED_KMH` é descartado e contado. A menos de 200 m do destino sai um único `delivery.driver_nearby`. O servidor encerra conexões com mais de 5 minutos, para redistribuí-las.

## Restaurante

| Chamada | Quem pode |
| --- | --- |
| `GET /restaurants`, `GET /restaurants/{id}/menu` | Público |
| `PUT /restaurants/{id}`, `PUT /restaurants/{id}/items/{item_id}` | Token de restaurante cujo `subject` é `{id}` |
| `GET /restaurants/{id}/orders?status=pending` | O mesmo |
| `POST /restaurants/{id}/orders/{order_id}/accept` e `/reject` | O mesmo |

`approvals` tem uma linha por pedido. Decidir é travar a linha, mudar o estado e gravar o evento no outbox. A resposta automática (`RESTAURANT_AUTO_ANSWER`, ligada no compose) usa o mesmo caso de uso do HTTP.

## Avisos

| Origem | Aviso |
| --- | --- |
| `awaiting_restaurant` | Pagamento aprovado |
| `preparing` | Restaurante aceitou |
| `driver_assigned` | Entregador a caminho do restaurante |
| `picked_up` | Pedido saiu para entrega |
| `delivery.driver_nearby` | Pedido chegando |
| `delivered` | Pedido entregue |
| `refunding` | Cancelado, estorno em andamento |
| `cancelled` | Estorno concluído, ou pedido cancelado |

Os textos saem em inglês, como a API. O consumidor só grava, e o envio roda fora dele. Eventos mais velhos que `NOTIFICATION_MAX_AGE` (1 h) não geram aviso.

## Tempo real

`GET /tracking/orders/{id}`, com o token do cliente dono do pedido. Pedido de outro cliente e pedido inexistente dão o mesmo `404`.

| Evento SSE | `id` | Dados |
| --- | --- | --- |
| `status` | O estado, como `picked_up` ou `picked_up+nearby` | `status`, `cancel_reason`, `pickup`, `dropoff`, `updated_at` |
| `nearby` | `picked_up+nearby` | `{}` |
| `location` | Nenhum | `latitude`, `longitude`, `recorded_at` |

Na reconexão, o gateway compara o `Last-Event-ID` com o que sabe e envia a diferença. Um comentário a cada 15 s mantém a conexão. Cada cliente tem uma fila curta de status e uma vaga para posição, que a mais nova sobrescreve. Quem não lê por 10 s é desconectado. A posição só sai entre a coleta e a entrega.

A página fica em `/tracking/`, sem framework: HTML, CSS e JavaScript servidos pelo próprio `realtime`, com o Leaflet e as fontes copiados no repositório. O link é `/tracking/#order=<id>&token=<jwt>`, ou só `#token=<jwt>` para abrir o cardápio. O que vem depois do `#` não chega ao servidor. A página chama o Order e o Restaurant direto do navegador, liberados por `WEB_ORIGIN`.

## Verificação sob falha

`cmd/invariants` lê os bancos e o Kafka e diz o que foi violado. Ele é usado pelo caos (`make chaos`) e pela carga (`make load`).

| Invariante | Como é verificada |
| --- | --- |
| Nenhum pedido perdido | Todo pedido aceito termina em `delivered` ou `cancelled` |
| Nenhuma cobrança duplicada | Uma cobrança aprovada por pedido no provedor |
| Um só estorno | `cancelled` com cobrança tem um; `delivered`, nenhum |
| Um só aviso de chegada | No máximo um `event_id` de `delivery.driver_nearby` por pedido |
| Nada preso | Outbox sem pendências e DLQ vazia |

O caos injeta uma falha por teste, só com `docker compose` e `docker network`: serviço morto, Kafka, Postgres, Redis ou Payment fora, rede cortada, provedor instável e eventos repetidos.

Os resultados estão no [relatório de carga](CARGA.md) e no [postmortem](POSTMORTEM.md). O e2e roda no CI. O caos e a carga completa rodam à mão.

## Limites conhecidos

- `picked_up` não tem saída automática, e `driver_assigned` só anda se aparecer um entregador.
- Um só broker e um só Postgres no compose: os testes provam recuperação, não alta disponibilidade.
- Um processo travado que mantém a conexão segura o advisory lock, e o outbox do serviço para.
- A DLQ não tem reprocessamento.
- `orders`, `payments`, `deliveries`, `approvals` e `notifications` crescem sem arquivamento.
- Acompanhar um pedido com mais de 24 horas dá `404`.
- O preço visto na página pode mudar antes do pedido. A resposta traz o total cobrado.
- Não há como apagar item nem fechar um restaurante: marca-se o item como indisponível.
- O simulador usa o segredo do JWT para emitir os próprios tokens.
- A política de uso dos mapas do OpenStreetMap precisa ser conferida antes de uma demo pública.

## Em aberto

- As rotas do simulador são sintéticas. `make routes` grava as reais a partir de um servidor OSRM.
- O p99 do ping não mede a rede do cliente, e não há medição em servidor dedicado.
