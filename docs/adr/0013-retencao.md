# 0013: Retenção do outbox e dos eventos processados

**Status:** aceita
**Data:** 2026-12-28

## Contexto

`outbox` e `processed_events` cresceriam sem limite, e a carga mostra o efeito disso.

## Decisão

Linhas publicadas do `outbox` saem depois de 72 h (`OUTBOX_RETENTION`), e `processed_events` depois de 14 dias (`PROCESSED_EVENTS_RETENTION`). Menos de 8 dias é recusado ao iniciar.

## Alternativas descartadas

- **Retenção de `processed_events` menor que a dos tópicos:** um evento relido depois de apagado o registro seria aplicado de novo.

## Consequências

As tabelas param de crescer. Quem aumentar a retenção dos tópicos (7 dias, o padrão do Kafka) precisa aumentar este prazo.
