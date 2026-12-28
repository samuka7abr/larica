# Regras para o agente

O projeto é o `larica`, uma plataforma de food delivery em Go, orientada a eventos. Leia `docs/PRD.md` para entender o produto e `docs/M2.md` para saber o que fazer agora. Se os dois discordarem deste arquivo, pare e pergunte.

## Como trabalhar

1. Pegue a primeira tarefa aberta de `docs/M2.md`. Uma tarefa por branch e por PR.
2. Escreva primeiro os testes dos casos listados na tarefa. Só depois a implementação.
3. Rode `make lint test`. Se mexeu em `proto/`, rode também `make proto` e inclua `gen/` no commit.
4. Abra o PR, marque a tarefa em `docs/M2.md` no mesmo PR e pare. Não comece a próxima antes do merge.

Mire em até 400 linhas por PR, sem contar `gen/`. Se passar disso, divida a tarefa.

A descrição do PR traz: o que mudou, a decisão mais discutível e a alternativa descartada, como testar e o que ficou de fora.

## Pare e pergunte antes de

- Mudar um `.proto`, um estado do pedido ou uma decisão do PRD
- Adicionar dependência, serviço ou ferramenta que o PRD não cita
- Alterar ou apagar um teste para ele passar
- Trabalhar em algo de um marco futuro

## Nunca

- Rodar `terraform apply` ou `destroy`, ou qualquer comando contra a AWS
- Fazer push na `main` ou merge do próprio PR
- Commitar segredo, nem de teste
- Escrever ADR: o autor escreve à mão. Sugira o tema na descrição do PR

## Regras de arquitetura

- **Banco:** cada serviço só acessa o próprio database.
- **Outbox:** a mudança de estado e o evento são gravados na mesma transação. Nenhum handler publica direto no Kafka.
- **Relay:** uma instância ativa por serviço, garantida por advisory lock no Postgres. Ele só marca a linha como publicada depois do ack do Kafka.
- **Consumidor idempotente:** o `event_id` é gravado na mesma transação do efeito. O offset só é confirmado depois do commit.
- **Falhas de consumo:** erro temporário (banco fora) repete com backoff e nunca vai para a DLQ. Mensagem inválida vai para a DLQ, e o consumo segue.
- **Kafka:** a chave é sempre o `order_id`. Cada tópico tem um só produtor.
- **Estado do pedido:** só o Order muda, só pela máquina de estados, com a linha do pedido travada na transação.
- **Dinheiro:** `int64` em centavos. Nunca float. O preço nunca vem do cliente.
- **Contratos:** número de campo removido vira `reserved`. Tipos gerados não entram no domínio; converta na borda.
- **Localização:** nunca passa pelo Kafka (M3).

## Código

- Código, comentários, commits e README em inglês. Documentos de `docs/` em português.
- Commits no padrão Conventional Commits.
- Domínio sem import de Kafka, Postgres ou HTTP.
- Relógio e gerador de ID são injetados, para o teste não depender de `time.Now`.
- Teste de integração usa Postgres e Kafka reais com testcontainers, sem mock de banco. Nada de `sleep` fixo: espere a condição, com prazo.
- Todo I/O recebe `context.Context`. Log com `slog`, sempre com `order_id` e `event_id` quando existirem.

## Estrutura

```
cmd/<servico>/        ponto de entrada
internal/<servico>/   domínio, casos de uso e adaptadores do serviço
internal/platform/    outbox, consumidor, postgres, telemetria
proto/  gen/          contratos e código gerado
charts/ deploy/       Helm e GitOps; o Terraform fica em outro repositório
```

Um serviço nunca importa `internal/` de outro.
