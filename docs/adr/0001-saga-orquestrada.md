# 0001: Saga orquestrada pelo Order

**Status:** aceita
**Data:** 2026-12-27

## Contexto

Um pedido passa por pagamento, restaurante e entrega, cada um em um serviço. Qualquer etapa pode recusar, demorar ou falhar, e o dinheiro já cobrado precisa voltar.

## Decisão

O Order orquestra a saga: publica o próximo comando, espera a resposta e é o único que muda o estado do pedido, pela máquina de estados, com a linha do pedido travada na transação.

## Alternativas descartadas

- **Coreografia, cada serviço reagindo ao evento do anterior:** o PRD quer um só dono do estado do pedido. Não há comparação mais detalhada registrada.

## Consequências

O fluxo, os prazos e a compensação ficam em um lugar, e uma transição inválida é recusada. Em troca, o Order conhece todas as etapas: uma etapa nova muda o Order.
