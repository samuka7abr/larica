# 0004: Consumidor idempotente e tratamento de falhas

**Status:** aceita
**Data:** 2026-12-28

## Contexto

A entrega é ao menos uma vez: o mesmo evento pode chegar de novo. Uma falha pode ser passageira (banco fora) ou definitiva (mensagem inválida).

## Decisão

O `event_id` é gravado em `processed_events` na mesma transação do efeito, e o offset só é confirmado depois do commit. Erro temporário repete com backoff e nunca vai para a DLQ. Mensagem inválida vai para a DLQ do grupo, e o consumo segue. Evento de tipo desconhecido é ignorado.

## Alternativas descartadas

- **Evento desconhecido na DLQ:** ela se encheria de mensagens válidas a cada contrato novo.
- **Registrar todo evento, mesmo o que o serviço não lê:** a 100 pedidos/s o commit de cada um deixava os consumidores para trás.

## Consequências

Repetir um evento não muda nada. A DLQ não tem reprocessamento. O registro precisa durar mais que a retenção dos tópicos ([0013](0013-retencao.md)).
