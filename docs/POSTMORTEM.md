# Postmortem: pedidos entregues sem o aviso de chegada no kind

Sem culpados. O ambiente era de teste, num cluster kind descartável: nenhum cliente real foi afetado.

> O cluster kind, os comandos `make kind*` e os arquivos de `deploy/` citados abaixo saíram deste repositório junto com a infraestrutura. O texto fica como registro da falha.

| | |
| --- | --- |
| Data | 29/12/2026 (horários em UTC) |
| Onde | kind com 1 control-plane e 2 workers, 2 réplicas de cada serviço e 1 `simulator` |
| Como apareceu | Caos do kind (`make kind-chaos`), ao matar o pod que publica o outbox do `restaurant` |
| Registro | [`test/chaos/results/2026-12-29-kind/`](../test/chaos/results/2026-12-29-kind/) |

Nesta máquina o Kafka do Strimzi não pôde ser baixado, e um broker `apache/kafka:4.1.0` fez o papel dele nas duas execuções que deram os números abaixo. Depois da correção, os mesmos testes passaram no CI com o Strimzi ([execução](https://github.com/samuka7abr/larica/actions/runs/52465419293), trecho em `run-3-ci.log`).

## Resumo

Os 17 pedidos do caso chegaram a `delivered`, sem pedido perdido e sem requisição com erro, mas **nenhum teve o `delivery.driver_nearby`**, o aviso de que o entregador está chegando. A falha injetada não causou isso: o outro pod assumiu o outbox em 200 ms. A causa era a configuração do `kind`, que já estava errada antes de qualquer falha.

## Linha do tempo

| Hora | O que aconteceu |
| --- | --- |
| 06:09:59 | O teste começa a criar 2 pedidos por segundo |
| ~06:10:03 | O pod que publica o outbox do `restaurant` é apagado; outro assume o lock em 200 ms |
| 06:10:24 | O último dos 17 pedidos chega a `delivered` (17,2 s em média) |
| ~06:15 | Depois de esperar 5 minutos, o verificador acusa 17 violações: `delivered without delivery.driver_nearby` |
| ~06:16 | A comparação com o compose mostra a diferença: lá o `delivery` aceita até 1.800 km/h, no `kind` valia o padrão de 150 |
| ~06:17 | `MAX_DRIVER_SPEED_KMH: 1800` em `deploy/environments/kind/delivery.yaml` |
| depois | A execução seguinte passa inteira |

## Efeito

No banco do `delivery`, somando as duas execuções:

| Entregas concluídas | Total | Com aviso de chegada |
| --- | --- | --- |
| Antes da correção | 401 | 38 (9%) |
| Depois da correção | 488 | 488 (100%) |

## Causa

O simulador anda 40 vezes mais rápido que uma moto (`SIM_SPEEDUP=40`) para os pedidos terminarem logo. O filtro de posições do `delivery` recusa o ping que exigiria uma velocidade acima de `MAX_DRIVER_SPEED_KMH`, e só volta a confiar depois de 20 s. O compose já subia o limite para 1.800; os valores do `kind` não. Com posições recusadas, o entregador quase nunca era visto a menos de 200 m do cliente, e o aviso não saía.

## O que segurou

- **O verificador de invariantes.** Ele cobra um aviso por pedido entregue quando a falha não interrompe os pings. Sem essa regra, o teste passaria.
- **A saga não depende do aviso.** Coleta e entrega são confirmadas pelo entregador, então os pedidos terminaram.
- **O relay.** O lock mudou de pod sem perda: a falha que se queria provar passou.

## O que falhou

- **Os testes que já rodavam no kind não olhavam o aviso.** `TestOrderIsTrackedInTheCluster` confere a posição no SSE e o `delivered`, e passava no CI.
- **A mesma configuração estava em dois lugares.** `SIM_SPEEDUP` e o limite de velocidade precisam andar juntos, e nada obriga isso.
- **O primeiro cenário do caos, o dreno, não viu.** Ele não cobra o aviso, porque o dreno interrompe os pings.

## Ações

| Ação | Estado |
| --- | --- |
| Subir o limite de velocidade no `kind` | Feito (M4/7) |
| Cobrar o aviso de chegada no kind a cada PR que mexer no ambiente | Feito na época. O caos do kind saiu deste repositório |
| Subir o limite junto em qualquer outro ambiente com `SIM_SPEEDUP` alto | Limite conhecido: nada cobra isso |

## Outros achados da mesma sessão

- **O substituto pode assumir o outbox antes da outra réplica.** A primeira versão do teste exigia a réplica antiga e falhou no `order` e no `payment`. O `delete --force` ainda manda `SIGTERM`, o lock só é solto quando o processo encerra, e quem pedir primeiro leva. O requisito é não perder nada, e isso valeu nos quatro serviços.
- **Uma conexão para um pod apagado pode ficar aberta sem resposta.** Depois de apagar o Postgres, o teste levou 2 minutos para ver o banco novo, por causa da própria conexão dele, que passa por `NodePort`. Os serviços seguiram: 256 pedidos aceitos e 1 requisição com erro nesse intervalo. O teste passou a limitar cada consulta a 5 s, e a volta foi medida em 5 s.
- **O `delete --force` não é uma queda sem aviso.** Essa é a do `SIGKILL` no caos do compose.

## O que esta execução não prova

Um broker e um Postgres só: os testes provam recuperação, não alta disponibilidade. Os tempos são de uma máquina de 4 CPUs que divide tudo, e não valem para produção.
