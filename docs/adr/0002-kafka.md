# 0002: Kafka, com o `order_id` como chave e um produtor por tópico

**Status:** aceita
**Data:** 2026-12-27

## Contexto

Os serviços trocam fatos de forma assíncrona. Os eventos de um mesmo pedido precisam chegar em ordem, e um consumidor precisa poder reler o que já passou.

## Decisão

Os eventos vão pelo Kafka, com o contrato em Protobuf. A chave é sempre o `order_id`, e cada tópico tem um só produtor.

## Alternativas descartadas

- **NATS ou SQS:** o PRD escolhe o Kafka pelo replay e pela ordem por pedido.

## Consequências

A ordem por pedido vem da partição, e o gateway de tempo real refaz o estado lendo os tópicos ([0010](0010-gateway-sem-banco.md)). Os tópicos têm 3 partições, então mais de 3 réplicas de um consumidor não ajudam. Os tópicos precisam ser criados antes: a criação automática fica desligada.
