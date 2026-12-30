# 0011: JWT com uma audiência por papel

**Status:** aceita
**Data:** 2026-12-28

## Contexto

Cliente, entregador, restaurante e o próprio Order chamam APIs. Não há cadastro de usuários nem tela de login.

## Decisão

Tokens HS256 com segredo compartilhado, emitidos por comando (`make token`), com uma `audience` por papel. O Order se identifica no gRPC interno com um token de serviço de 1 minuto.

## Alternativas descartadas

- **RS256 com chave pública:** só um comando emitia tokens quando a escolha foi feita.
- **Porta gRPC interna sem autenticação:** nenhum método fica aberto.

## Consequências

Um token de um papel não vale em outro. Quem tem o segredo emite qualquer token: o Order e o simulador emitem os próprios. Autenticação de verdade é trabalho fora do escopo atual.
