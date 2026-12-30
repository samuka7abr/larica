# 0014: O repositório guarda só o software

**Status:** aceita
**Data:** 2026-12-29

## Contexto

O projeto começou com código e infraestrutura no mesmo repositório.

## Decisão

Kubernetes, GitOps e cloud ficam fora. Aqui ficam o código, os contratos, o ambiente local em `docker compose` e o CI, que publica as imagens no GHCR.

## Alternativas descartadas

- **Manter a infraestrutura junto:** o autor quer este repositório focado no software e nos microsserviços.

## Consequências

Quem chega lê só o sistema. As metas de latência em servidor continuam sem medição, e a infraestrutura precisa acompanhar variáveis, tópicos e imagens daqui.
