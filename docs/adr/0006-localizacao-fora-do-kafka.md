# 0006: Localização por Redis Pub/Sub, fora do Kafka

**Status:** aceita
**Data:** 2026-12-27

## Contexto

Cada entregador manda a posição a cada poucos segundos. Cada posição substitui a anterior.

## Decisão

A posição vai para o Redis, com TTL, e é distribuída por Pub/Sub. Ela nunca passa pelo Kafka nem pelos logs.

## Alternativas descartadas

- **Publicar as posições no Kafka:** perder uma posição não tem efeito, então guardar e reler não serve para nada.

## Consequências

O caminho da posição é curto e não enche os tópicos. O Pub/Sub perde mensagem, o que é aceitável para a posição. Fatos como o aviso de chegada continuam no Kafka.
