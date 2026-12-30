# 0012: Aviso gravado pelo consumidor e enviado por outro laço

**Status:** aceita
**Data:** 2026-12-29

## Contexto

O Notification manda um aviso por fato do pedido, sem repetir, e o provedor pode ser lento ou falhar.

## Decisão

O consumidor só grava o aviso. Outro laço reserva o pedido, solta a transação, envia em ordem e marca. A chave `order_id:kind` é guardada no provedor, então repetir o envio não duplica.

## Alternativas descartadas

- **Chamar o provedor dentro do consumidor:** um provedor lento travaria a partição.

## Consequências

A entrega é ao menos uma vez, com efeito único no provedor. Um aviso já ultrapassado por outro mais adiante é descartado.
