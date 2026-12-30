# 0009: Preço por gRPC síncrono ao criar o pedido

**Status:** aceita
**Data:** 2026-12-28

## Contexto

O Order precisa do preço e da disponibilidade atuais, que são do Restaurant. O preço nunca vem do cliente.

## Decisão

O Order pergunta ao Restaurant por gRPC ao criar o pedido e grava a foto (nome, preço, posição) junto com ele. É a única chamada síncrona entre serviços.

## Alternativas descartadas

- **Replicar o cardápio por eventos:** o PRD decide pela consulta direta (RES-4). Não há comparação mais detalhada registrada.

## Consequências

Não há tópico de cardápio nem cópia para envelhecer. Com o Restaurant fora, não se cria pedido: `503` com `Retry-After`. Um item que sai do ar entre a cotação e o aceite é recusado, e o pedido é estornado.
