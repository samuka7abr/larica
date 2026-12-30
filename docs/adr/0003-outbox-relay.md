# 0003: Outbox com relay em Go

**Status:** aceita
**Data:** 2026-12-28

## Contexto

Gravar no banco e publicar no Kafka são duas operações. Se uma falhar, o estado e o evento divergem.

## Decisão

O evento é gravado em uma tabela `outbox` na mesma transação da mudança. Um relay em Go publica na ordem de gravação, uma instância ativa por serviço (advisory lock), e só marca a linha depois do ack. Ele consulta o banco a cada 100 ms.

## Alternativas descartadas

- **Debezium:** o relay é código do projeto, sem mais um componente para operar.
- **`LISTEN/NOTIFY` para acordar o relay:** ainda precisaria da consulta periódica como garantia.

## Consequências

Nada se perde com o Kafka fora. Um evento pode sair duas vezes, por isso todo consumidor é idempotente ([0004](0004-consumidor-idempotente.md)). Há até 100 ms de latência por etapa da saga. Um processo travado que mantém a conexão segura o lock, e o outbox daquele serviço para.
