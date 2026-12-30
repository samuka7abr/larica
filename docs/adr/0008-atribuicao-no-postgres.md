# 0008: Atribuição decidida no Postgres, Redis só como índice

**Status:** aceita
**Data:** 2026-12-28

## Contexto

Um entregador não pode receber dois pedidos, mesmo com várias instâncias do Delivery, e o Redis pode ser apagado a qualquer momento.

## Decisão

O Redis responde quem está perto. Quem decide é o Postgres: atribuir é inserir em `busy_drivers` (`driver_id` é a chave) na mesma transação que muda a entrega e grava o evento.

## Alternativas descartadas

- **Trava no Redis:** perder o Redis não pode dar dois pedidos a um entregador.
- **Tirar o entregador do índice antes de perguntar ao Postgres:** o Redis deixaria de ser só um índice.

## Consequências

`FLUSHALL` no Redis não duplica entrega. Cada tentativa custa uma transação, e uma busca pode perder a corrida e tentar o próximo.
