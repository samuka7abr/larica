# Documentação

| Documento | O que tem |
| --- | --- |
| [PRD](PRD.md) | O produto, os requisitos e as metas |
| [Arquitetura](ARQUITETURA.md) | Serviços, eventos, prazos, corridas, tempo real e limites conhecidos |
| [Relatório de carga](CARGA.md) | Degraus de pedidos e de entregadores, medidos em uma máquina local |
| [Postmortem](POSTMORTEM.md) | Uma falha achada pelos testes de caos |
| [Decisões](DECISOES.md) | Registro curto, em ordem, das escolhas feitas durante o desenvolvimento |

## ADRs

Decisões de arquitetura, no formato do [modelo](adr/0000-modelo.md). Foram escritas em 29/12/2026, a pedido do autor, a partir do PRD, dos planos e das descrições de PR. A data de cada uma é a da decisão.

| ADR | Decisão |
| --- | --- |
| [0001](adr/0001-saga-orquestrada.md) | Saga orquestrada pelo Order |
| [0002](adr/0002-kafka.md) | Kafka, com o `order_id` como chave |
| [0003](adr/0003-outbox-relay.md) | Outbox com relay em Go |
| [0004](adr/0004-consumidor-idempotente.md) | Consumidor idempotente e tratamento de falhas |
| [0005](adr/0005-um-database-por-servico.md) | Um database por serviço |
| [0006](adr/0006-localizacao-fora-do-kafka.md) | Localização por Redis, fora do Kafka |
| [0007](adr/0007-sse.md) | Server-sent events para o cliente |
| [0008](adr/0008-atribuicao-no-postgres.md) | Atribuição decidida no Postgres |
| [0009](adr/0009-cotacao-grpc.md) | Preço por gRPC ao criar o pedido |
| [0010](adr/0010-gateway-sem-banco.md) | Gateway de tempo real sem banco |
| [0011](adr/0011-tokens-com-audience.md) | JWT com uma audiência por papel |
| [0012](adr/0012-aviso-fora-do-consumidor.md) | Envio de aviso fora do consumidor |
| [0013](adr/0013-retencao.md) | Retenção do outbox e dos eventos processados |
| [0014](adr/0014-so-software.md) | O repositório guarda só o software |

Os planos dos marcos M1 a M5 saíram da árvore quando o projeto ficou pronto. Eles continuam no [histórico](https://github.com/samuka7abr/larica/tree/de257995fcc32956ac8d103236bd62dfd15f1ae5/docs).
