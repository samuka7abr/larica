# 0005: Um database por serviço na mesma instância

**Status:** aceita
**Data:** 2026-12-27

## Contexto

Um serviço não pode depender das tabelas de outro, e o ambiente precisa subir em uma máquina.

## Decisão

Um Postgres, com um database e um usuário por serviço, sem acesso aos outros. O acesso é por `pgx` e `sqlc`: SQL explícito, com tipos gerados.

## Alternativas descartadas

- **Uma instância por serviço:** o isolamento lógico basta sem o custo de várias instâncias.

## Consequências

Nenhum serviço consegue ler o banco de outro. A instância é um ponto único: ela fora para todos, e a carga de um afeta os demais.
