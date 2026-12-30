# Guia para quem desenvolve no larica

O `larica` é uma plataforma de food delivery em Go, orientada a eventos. Este guia vale para pessoas e agentes. Antes de mexer, leia [`docs/ARQUITETURA.md`](docs/ARQUITETURA.md). O porquê das escolhas está em [`docs/adr/`](docs/adr/), e o produto em [`docs/PRD.md`](docs/PRD.md). Se o código e um documento discordarem, pare e pergunte.

## Fluxo de trabalho

1. Uma mudança por branch e por PR. Mire em até 400 linhas, sem contar `gen/` e `sqlcgen/`.
2. Escreva primeiro os testes dos casos. Só depois a implementação.
3. Rode `make lint test`. Mexeu em `proto/`: `make proto`. Mexeu em consulta ou migração: `make sqlc`. O código gerado vai no commit.
4. Mexeu em compose, fluxo entre serviços ou página: rode `make e2e`.
5. A descrição do PR traz: o que mudou, a decisão mais discutível com a alternativa descartada, como testar e o que ficou de fora.
6. Merge só com o CI verde e com a permissão do autor. Nunca push direto na `main`.

Decisão tomada no caminho entra em [`docs/DECISOES.md`](docs/DECISOES.md). Se ela muda a arquitetura, ganha um ADR no formato de [`docs/adr/0000-modelo.md`](docs/adr/0000-modelo.md), sem inventar motivo que não existiu.

## Comandos

| Comando | O que faz |
| --- | --- |
| `make up` / `make down` / `make clean` | Sobe, derruba, ou derruba e apaga os dados |
| `make lint test` | Linters e testes, com containers reais |
| `make proto` / `make proto-breaking` | Gera os contratos e confere a compatibilidade com a `main` |
| `make sqlc` | Gera o código das consultas |
| `make e2e` | Cenários de ponta a ponta (precisa de Node e do Chromium do Playwright) |
| `make web-test` | Só a página, sem subir o sistema |
| `make demo` | Cria um pedido e imprime o link que o acompanha |
| `make chaos` / `make load` | Falhas injetadas e medição de carga |
| `make token` | JWT de teste (`CUSTOMER=`, `DRIVER=` ou `RESTAURANT=`) |

## Estrutura

```
cmd/<servico>/                 ponto de entrada: lê o ambiente e monta as peças
internal/<servico>/domain/     regras, sem Kafka, Postgres nem HTTP
internal/<servico>/app/        casos de uso
internal/<servico>/adapters/   o que fala com o mundo:
    events/                    borda com o Kafka: decodifica e codifica Protobuf
    pg/                        migrações, consultas, sqlcgen e repositório
    httpapi/  grpcapi/         HTTP e gRPC
    positions/  provider/      Redis e provedores simulados
internal/order/                ainda no layout antigo: domínio na raiz, adaptadores ao lado de app/
internal/platform/             o que todo serviço usa
proto/  gen/                   contratos e código gerado
compose/                       configuração local e observabilidade
test/                          e2e, saga, carga, caos e página
```

## Regras de arquitetura

- **Banco:** cada serviço só acessa o próprio database.
- **Outbox:** a mudança de estado e o evento são gravados na mesma transação (`outbox.Write`). Nenhum handler publica direto no Kafka.
- **Relay:** uma instância ativa por serviço, por advisory lock. A linha só é marcada depois do ack do Kafka.
- **Consumidor idempotente:** o efeito usa só a transação recebida pelo handler, onde o `event_id` também é gravado.
- **Falhas de consumo:** erro temporário repete com backoff e nunca vai para a DLQ. Mensagem inválida (`consumer.ErrInvalid`) vai para a DLQ.
- **Kafka:** a chave é sempre o `order_id`. Cada tópico tem um só produtor.
- **Estado do pedido:** só o Order muda, só pela máquina de estados, com a linha travada na transação.
- **Direção das dependências:** `adapters/` importa `app/`, `app/` importa `domain/`, e `domain/` não importa nada do projeto. O caso de uso declara em `app/ports.go` o que precisa (banco, provedor, índice), e o `cmd/` liga o adaptador. O `depguard` trava isso. O único adaptador que importa outro é `pg`, que usa `events` para gravar estado e evento na mesma transação. O simulador é a exceção: ele é só um cliente gRPC, e o `app/` dele fala o contrato direto.
- **Serviços:** um nunca importa `internal/` de outro. A única chamada síncrona é a cotação de preço, do Order para o Restaurant.
- **Dinheiro:** `int64` em centavos. Nunca float. O preço nunca vem do cliente.
- **Contratos:** só mudança compatível. Número de campo removido vira `reserved`. Tipos gerados não entram no domínio.
- **Localização:** nunca passa pelo Kafka nem por log.
- **Escopo:** o repositório guarda só o software. Kubernetes, Terraform e cloud não entram.

## Código

- Código, comentários, commits e README em inglês. Documentos de `docs/` em português.
- Commits no padrão Conventional Commits.
- Relógio e gerador de ID são injetados. IDs de evento são UUIDv7.
- Teste de integração usa Postgres, Kafka e Redis reais (`internal/platform/testenv`), sem mock de banco. `time.Sleep` é proibido: espere a condição com `testenv.Eventually`.
- Todo I/O recebe `context.Context`. Log com `slog`, com `order_id` e `event_id` quando existirem. Nada de dado pessoal em log.
- Configuração vem de variável de ambiente, lida em `cmd/` com `service.Env` e `service.EnvOr`.

## Serviço novo

`payment` é o menor exemplo completo de serviço que consome e publica. Na ordem:

1. **Contrato.** Eventos em `proto/larica/events/<nome>/v1/`, com um envelope que leva `EventMetadata` e um `oneof payload`. O `type` do metadado é o nome do campo (`payment_refund_requested` vira `payment.refund_requested`). `make proto`.
2. **Domínio** em `internal/<nome>/domain/`, com os testes antes.
3. **Banco.** Migrações em `internal/<nome>/adapters/pg/migrations/` (goose), consultas em `queries.sql`, uma entrada em `sqlc.yaml` e `make sqlc`. O `Migrate` chama `worker.Migrate` e as migrações do serviço.
4. **Casos de uso** em `app/`, recebendo relógio e gerador de ID, com as interfaces em `app/ports.go`. O `Tx` é o que o caso de uso faz dentro de uma transação, e `pg.In` o liga à do consumidor. Grave estado e evento na mesma transação.
5. **Borda** em `adapters/events/`: `consumer.NewFilteredRoute` para o que o serviço lê, `Encode` para o que publica. A rota recebe `pg.In` para entregar o `Tx` ao caso de uso.
6. **Binário** em `cmd/<nome>/main.go`: `service.Main`, `postgres.Open`, migrações, `ready()` e `worker.Run` (consumidor, relay e limpeza). Com API, rode as duas com `service.RunAll`.
7. **Lint.** Em `.golangci.yml`, uma regra `only-<nome>` e o `domain/` do serviço na lista `allow` da regra `app`.
8. **Ambiente local:**
   - `compose.yaml`: o serviço, e em `postgres` o nome em `SERVICES` e a senha `<NOME>_DB_PASSWORD`
   - `scripts/env.sh`: a mesma senha
   - `compose/kafka/topics.txt`: o tópico novo e as DLQs `<tópico>.<nome>.dlq`
   - `compose/prometheus/prometheus.yml`: o alvo `<nome>:9100`
9. **CI.** O nome nas matrizes `images` e `publish` de `.github/workflows/ci.yml`.
10. **Testes do sistema.** O grupo em `test/e2e/e2e_test.go` e `test/chaos/degraded_test.go`, a lista de `test/chaos/outage_test.go` e, se entrar no trace do pedido, `test/e2e/tracing_test.go`. Se mexer na saga, `test/saga`.
11. **Documentos.** `docs/ARQUITETURA.md`, o README e, se couber, um ADR.

O banco só é criado em volume vazio: depois de somar um serviço, rode `make clean` antes do `make up`.

Um módulo que cabe em um serviço existente (uma rota, um evento, um caso de uso) segue os passos 1 a 5 dentro da pasta dele. Serviço novo só quando há dados e ciclo de vida próprios.

## Pare e pergunte antes de

- Mudar um estado do pedido, um requisito do PRD ou uma decisão de um ADR
- Fazer mudança incompatível em um `.proto`
- Adicionar dependência, serviço ou ferramenta nova
- Alterar ou apagar um teste para ele passar

## Nunca

- Commitar segredo, nem de teste
- Rodar qualquer comando contra um ambiente fora da sua máquina
