# Decisões tomadas durante o desenvolvimento

Registro curto do que foi decidido sem estar no PRD, para o autor auditar. As decisões de arquitetura têm um [ADR](adr/).

## Do autor

| Data | Decisão |
| --- | --- |
| 29/12/2026 | O autor pediu os ADRs ao agente, e os planos dos marcos saíram da árvore |
| 29/12/2026 | O repositório fica só com o software. A infraestrutura saiu dele, com os documentos dela |
| 28/12/2026 | O agente decide o que o PRD não cobre e registra aqui. Nos `.proto`, só mudança compatível |
| 28/12/2026 | O agente faz o merge dos PRs com CI verde, e o autor audita depois |

## Do agente

| Data | Decisão | Alternativa descartada | Motivo |
| --- | --- | --- | --- |
| 28/12/2026 | Grafana Tempo guarda os traces | Jaeger | Fica no mesmo Grafana das métricas |
| 28/12/2026 | Trivy procura vulnerabilidades nas imagens | Varredura do registry | Bloqueia antes de publicar |
| 28/12/2026 | Imagens no GHCR | ECR | O CI não precisa de acesso à AWS, e o repositório continua independente da infraestrutura |
| 28/12/2026 | Só vulnerabilidade crítica com correção publicada bloqueia a imagem | Bloquear também as sem correção | Sem versão para atualizar, a `main` ficaria parada sem nada a fazer |
| 28/12/2026 | O CI publica o mesmo arquivo de imagem que foi varrido, em `linux/amd64` e `linux/arm64` | Reconstruir no job de publicação | O digest publicado é o que passou na varredura, e o job com permissão de escrita não executa código de terceiros |
| 29/12/2026 | O `order` abre pelo menos 12 conexões com o banco; `pool_max_conns` na URL continua mandando | Aumentar o pool de todos os serviços | Na carga de 100 pedidos/s só o `order` ganhou com isso; com o pool maior em todos, os consumidores dos outros atrasaram mais |
| 28/12/2026 | Liveness e readiness não verificam Postgres nem Kafka | Falhar o probe quando a dependência cai | Reiniciar o pod não traz a dependência de volta, e todas as réplicas sairiam do ar juntas |
| 28/12/2026 | Entregador atribuído depois do prazo do `preparing`, mas antes de o Order expirar o pedido, é aceito | Ignorar, como o aceite atrasado do restaurante | O Delivery não conhece esse prazo, e um entregador achado vale mais que um estorno |
| 28/12/2026 | A migração dá 10 minutos aos pedidos que já estavam em `preparing` | Vencer na hora, como na migração dos primeiros prazos | Pedido em andamento durante a atualização não é estornado à toa |
| 28/12/2026 | Redis sem persistência e sem porta publicada na máquina | Volume e porta 6379 aberta | Só guarda a última posição, que pode ser perdida. `docker compose exec redis redis-cli` resolve a inspeção |
| 28/12/2026 | O serviço sobe mesmo com o Redis fora | Exigir resposta ao iniciar, como no Postgres | A verdade fica no Postgres, e o Redis é só um índice |
| 28/12/2026 | Entregador que perde o prazo da coleta vai para o fim da fila daquela entrega | Excluir para sempre | Se ele for o único por perto, o pedido ficaria preso |
| 28/12/2026 | O prazo da busca conta do `occurred_at` do pedido de entrega | Contar de quando a mensagem foi lida | Atraso no Kafka não estica a espera do cliente |
| 28/12/2026 | Streams gRPC terminam assim que o serviço começa a parar | Esperar por eles | Gastariam os 10 s de parada em todo deploy. O entregador reconecta em outra instância |
| 28/12/2026 | Sem health service do gRPC | Incluir o padrão | `/healthz` e `/readyz` já respondem na porta de métricas, e seria um método sem token |
| 28/12/2026 | O trace é aberto por um painel próprio no Grafana (`/d/larica-traces`) | Explore, ou dar papel de Editor ao acesso anônimo | O visitante anônimo não tem Explore, e o acesso continua só de leitura |
| 28/12/2026 | Busca por entregador que falha no Redis conta como tentativa, com 1 s de prazo por busca | Repetir na hora, sem limite | Com o Redis fora, o pedido espera a próxima rodada em vez de ocupar o laço |
| 28/12/2026 | Entregador sem posição recente sai do índice quando a busca o encontra, e a busca se repete | Um laço só para limpar | Quem procura já sabe quem sumiu |
| 28/12/2026 | O gateway só abre a porta pública depois de ler os tópicos até o fim | Atender durante a leitura | O cliente veria um status antigo |
| 28/12/2026 | O gateway não cria spans na leitura nem em `/tracking/` | Um span por evento e por conexão | Uma conexão dura o pedido inteiro, e cada réplica lê tudo: o trace só ganharia ruído |
| 28/12/2026 | Mensagem que o gateway não entende é pulada e contada em `larica_skipped_messages_total` | DLQ | Ele não tem grupo nem efeito a refazer, e cada réplica mandaria a sua cópia |
| 29/12/2026 | Evento do tópico que o serviço não lê é confirmado no Kafka sem abrir transação e sem ir para `processed_events` | Registrar todo evento, como antes | São a maioria do `orders`; a 100 pedidos/s o commit de cada um deixava os consumidores para trás, e sem efeito não há o que repetir |
| 29/12/2026 | Se o handler não usa a transação, o registro do evento faz commit sem esperar o disco (`synchronous_commit` desligado só nela) | Esperar o disco em todo commit | Perder essa linha numa queda só traz de volta um evento que não faz nada |
| 28/12/2026 | O gateway esquece em 24 h o pedido que não terminou | Guardar para sempre | A memória cresceria sem limite |
| 28/12/2026 | Posição mais de 5 s adiantada ou mais de 30 s atrasada é descartada | Só exigir ordem | Sem o segundo limite, um ping velho valeria depois que o Redis esquece o entregador |
| 28/12/2026 | O filtro de velocidade aceita 100 m a mais, e uma posição só barra as próximas por 20 s | Limite exato e sem prazo | Celular parado parece andar, e uma posição errada não prende o entregador |
| 28/12/2026 | A gravação da posição no Redis é um script Lua que confere qual era a última | Comparar só na memória de cada stream | O filtro vale entre conexões e instâncias do mesmo entregador |
| 28/12/2026 | O cliente pode receber posição por até 1 s depois da entrega | Marcar o fim no Redis | A marca falharia com o Redis fora, e a página já ignora posição de pedido terminado |
| 28/12/2026 | O stream do entregador termina quando o token vence | Esperar a troca de conexão, a cada 5 min | O acesso acaba na hora marcada |
| 28/12/2026 | Com o Postgres fora, o stream não diz nada sobre a entrega | Responder "sem entrega" | O entregador largaria um pedido que ainda é dele |
| 28/12/2026 | Rotas do simulador gravadas no repositório, com `make routes` para regravar (reais desde 30/12/2026, via OSRM) | Consultar o OSRM durante a execução | A demo roda sem internet. O servidor do OSRM não é acessível no ambiente do agente, então a gravação rodou uma vez no GitHub Actions |
| 28/12/2026 | O simulador repete as coordenadas do catálogo, e um teste confere que são iguais | Importar o catálogo do Order | Um serviço não importa `internal/` de outro |
| 28/12/2026 | O simulador abre no máximo 50 entregadores por conexão | 100, o limite usual de chamadas simultâneas | Com a conexão cheia de streams, a confirmação de coleta esperaria para sempre |
| 28/12/2026 | Traces guardados por 14 dias no compose | Sem limite | O volume local não cresce para sempre |
| 28/12/2026 | Os blocos do mapa são pedidos com `referrerPolicy: origin` | Nenhum `Referer` | A política de uso do OpenStreetMap exige `Referer`; só a origem é enviada |
| 28/12/2026 | O teste da página roda o handler Go real atrás de um proxy em Node | Servir os arquivos pelo Node | A política e o template não divergem do serviço. O job precisa de Go e Node |
| 28/12/2026 | Só o laço do hub do gateway fala com o Redis | Ler o Redis na requisição de cada cliente | O status não atrasa com o Redis fora, e a reconexão fica num lugar só |
| 28/12/2026 | Posição lida da chave do Redis não entra na métrica de latência | Medir todo envio | Ela pode ter até 60 s e não mede a entrega de um ping |
| 28/12/2026 | `make token` com `DRIVER` e `RESTAURANT` juntos vale o `DRIVER` | Recusar a combinação | Segue a regra que já valia entre `DRIVER` e `CUSTOMER` |
| 29/12/2026 | O teste do seguidor lento espera a entrega terminar antes de ler o dele, com a mesma asserção | Repetir o job no CI, ou ler até chegar a posição 5 | O teste falhava por corrida dele mesmo, e ler em laço afrouxaria o que ele prova |
| 29/12/2026 | `DRIVER_SEARCH_TIMEOUT` (2 min) e `PICKUP_TIMEOUT` (15 min) configuram os prazos do Delivery | Constantes no código | O e2e testa o pedido sem entregador sem esperar 2 minutos |
| 29/12/2026 | No compose, 30 entregadores a 40 vezes a velocidade real, com ping a cada 1 s | Velocidade real | Um pedido chega em cerca de 20 s, dentro do prazo dos cenários que já existem |
| 29/12/2026 | No cardápio por HTTP, campo ausente (`latitude`, `longitude`, `available`) é recusado com 422 | Assumir zero ou `false` | Um campo esquecido tiraria o item do ar ou mudaria o restaurante de lugar |
| 29/12/2026 | `GET /restaurants` devolve um objeto `{"restaurants": [...]}`, e os `PUT` devolvem 200 com o que foi salvo | Lista solta e 204 | A resposta pode ganhar campos sem quebrar quem lê |
| 29/12/2026 | Sem cardápio, o Order pede `Retry-After: 5` e tenta reconectar ao restaurante com espera de no máximo 5 s | O backoff padrão do gRPC, de até 120 s | O pedido volta a ser aceito logo depois que o restaurante volta |
| 29/12/2026 | O Order espera a cotação do cardápio por até 3 s, e não mais 1 s | Repetir a cotação dentro do Order | Numa rajada no CI um pedido recebeu 503 com o restaurante de pé; repetir somaria carga justamente quando ele está lento, e esperar não |
| 29/12/2026 | Cotação fora do contrato (sem posição, ou preço que não está em BRL) vira 500 | Responder 503 ou gravar o que veio | É defeito, e tentar de novo não resolve |
| 29/12/2026 | O script do k6 é testado em `go test`, rodando o k6 em um container contra uma API falsa | Só rodar o smoke | Prova que cada limite violado faz o comando falhar, o que um ambiente saudável não mostra |
| 29/12/2026 | A carga espera até 240 s pelo estado final de cada pedido, e `cancelled` conta como final | Exigir `delivered` | Sob carga pode faltar entregador, e o pedido estornado não ficou preso. O prazo cobre a busca (2 min) e a entrega |
| 29/12/2026 | No teste de carga, o acompanhamento é uma opção do `orders.js` (`TRACKING_URL`) | Um script separado | A criação, o JWT e os limites não se duplicam |
| 29/12/2026 | Cada escada de carga para no seu primeiro degrau violado, e a outra ainda roda | Parar tudo no primeiro limite | O relatório ficaria sem os números de entregadores |
| 29/12/2026 | Degraus de pedidos com 30 entregadores por pedido/s, e os de entregadores a 3 pedidos/s, com ping a cada 4 s | A frota de 30 do compose | Sem entregadores de sobra, a escada de pedidos mediria a falta deles |
| 29/12/2026 | Um degrau também é violado se o gerador deixar de criar mais de 1% dos pedidos, se nenhum ping for medido ou se faltar entregador conectado | Só os limites do k6 | O degrau passaria sem ter aplicado a carga |
| 29/12/2026 | `make load` usa o projeto `larica-load` do compose e apaga os volumes dele entre os degraus | Reusar o projeto do `make up` | Os dados do ambiente local não são tocados |
| 29/12/2026 | O dono do pedido é gravado mesmo quando o evento é velho demais para gerar aviso | Descartar o evento inteiro | Um `delivery.driver_nearby` recente ficaria esperando para sempre por um dono |
| 29/12/2026 | O Playwright com o sistema no ar tem config própria (`live.config.js`) e reinicia os serviços de dentro do teste | Misturar com os testes da página, que usam um gateway falso | `make web-test` continua rápido e sem Docker |
| 29/12/2026 | `make demo` deixa os entregadores a 4 vezes a velocidade real, e o teste da página a 6 | Os 40 vezes do compose | A 40 vezes, a corrida acaba antes de alguém abrir o link ou de um serviço reiniciar |
| 29/12/2026 | O link do `make demo` é o mesmo que o Playwright abre | O teste montar o próprio link | Se o `make demo` quebrar, o CI acusa |
| 29/12/2026 | A cotação lê o cardápio inteiro do restaurante e filtra em memória; um item pedido duas vezes vem uma vez | Uma consulta só com os IDs pedidos | Reaproveita o caso de uso da leitura, e o cardápio é pequeno |
| 29/12/2026 | A resposta entra no trace pelo span do consumidor, gravado no `approvals` | O `traceparent` do evento do Order | Mantém na cadeia a passagem pelo restaurante, como o stub fazia |
| 29/12/2026 | Pedido de restaurante desconhecido é recusado com o motivo `closed` | `item_unavailable` | O contrato não tem um motivo próprio, e o problema não é um item |
| 29/12/2026 | Aceite já recusado continua `rejected` quando o pedido vai para `REFUNDING` | Marcar como `cancelled`, como os demais | O estorno é causado pela recusa, e repetir a recusa continua respondendo 200 |
| 29/12/2026 | O aceite confere o cardápio de novo; se um item saiu, o pedido é recusado e a chamada recebe o conflito | Conferir só quando o pedido chega | O item pode sair entre a chegada e o aceite, e o M5 manda recusar |
| 29/12/2026 | Recusar de novo com outro motivo é a mesma resposta, e vale o primeiro motivo | Tratar como resposta contrária (409) | O pedido já foi recusado, e o evento já saiu |
| 29/12/2026 | Cada conflito ao responder um pedido tem um código próprio no 409 | Um código só | Quem chama sabe se o prazo venceu, o pedido foi cancelado ou já tinha resposta |
| 29/12/2026 | A resposta automática olha um pedido por transação e, sem pedidos, volta a olhar em 200 ms | Lotes, ou um `LISTEN` do Postgres | É para a demonstração, e uma transação por pedido é a mais simples |
| 29/12/2026 | O envio de avisos reserva o pedido por 30 s e envia em até 20 s; as tentativas ficam na coluna `orders.attempts` | Manter a espera em memória | A espera de 1 s a 1 min vale entre instâncias e sobrevive a um reinício, e a reserva vence sozinha se a instância cair |
| 29/12/2026 | O `restaurant` só fica pronto quando o HTTP e o gRPC aceitam conexões | Pronto ao abrir o primeiro | Quem chama um dos dois não pode receber tráfego recusado |
| 29/12/2026 | O `realtime` recebe `ORDER_API_URL` e `RESTAURANT_API_URL`, escreve as duas na página e as libera no `connect-src` | Endereços fixos no JavaScript | A porta e o host mudam com o ambiente, e a política de segurança continua fechada para o resto |
| 29/12/2026 | `WEB_ORIGIN` é uma origem só; o CORS libera `GET` e `POST`, sem credenciais, e vazio desliga | Lista de origens, ou `*` | A página é uma, e o token vai no cabeçalho, não em cookie |
| 29/12/2026 | A página faz o pedido quando o link traz só o token (`/tracking/#token=...`), e o endereço de entrega começa na Praça da Sé e se ajusta tocando no mapa | Tela de login, ou campos de latitude e longitude | Login está fora do M5, e ninguém digita coordenada |
| 29/12/2026 | A `Idempotency-Key` é guardada com o corpo do pedido e só muda quando o corpo muda | Uma chave nova a cada clique | Repetir depois de um erro ou de um reload não cria um segundo pedido |
| 29/12/2026 | `make demo` imprime o link do cardápio na saída de erro, depois do link do pedido | Dois links na saída padrão | O teste da página usa a saída padrão como o link a abrir |
| 29/12/2026 | A página `/tracking/` é pública e só o stream `/tracking/orders/{id}` exige token no gateway | Token também na página | O navegador não manda cabeçalho ao abrir um link, e o token fica no fragmento |
| 29/12/2026 | O job `e2e` pode levar até 45 min | Dividir o job em dois | Ele já leva 22 min; dividir só o smoke de carga tiraria cerca de 2 min e subiria o ambiente duas vezes |
| 29/12/2026 | O CI continua publicando as imagens no GHCR; só o job que gravava a tag na `main` saiu | Parar de publicar | Imagem pronta é do software, e a infraestrutura vai precisar dela |
| 29/12/2026 | O `postmortem` do aviso de chegada fica aqui, com uma nota sobre o ambiente que saiu | Levar junto com a infraestrutura | O PRD pede um postmortem, e a lição é sobre o filtro de posições |
| 29/12/2026 | Dois testes que só rodavam no kind viraram testes do Compose: serviço morto no meio da saga e duas instâncias de Delivery e do gateway | Apagar com o kind | Provam o software, e não o cluster |
| 29/12/2026 | O `notification` reserva o pedido do aviso pendente mais antigo, por um índice parcial | Coluna `has_pending` em `orders`, ordenando pela reserva anterior | O custo da reserva não cresce com a fila, sem trava extra quando um aviso chega durante a devolução |
| 29/12/2026 | O `delivery` faz até 8 buscas de entregador ao mesmo tempo, com pelo menos 12 conexões; o entregador que uma busca está tentando é pulado pelas outras, em memória | Uma busca por vez; ou tirar o entregador do Redis antes de perguntar ao Postgres | Uma por vez não acompanha 100 pedidos/s, e o Redis continua sendo só um índice |
| 29/12/2026 | O `restaurant` não grava em `processed_events` as mudanças de estado que ignora, e abre pelo menos 12 conexões. Dois testes mudaram junto | Gravar o evento e baratear a transação | O `delivery` já filtra assim, e o evento ignorado não tem efeito a repetir |
| 29/12/2026 | O consumidor lê tudo o que está em buffer, com até 64 KiB por partição em cada busca | Uma goroutine por partição, com fila própria | Devolve o paralelismo quando há fila sem precisar tratar rebalanceamento |

## Do agente, do plano do tempo real

| Decisão | Alternativa descartada | Motivo |
| --- | --- | --- |
| Delivery cancela ao ler `order.status_changed` | Comando `delivery.cancel_requested` | O fato já chega, em ordem, e o contrato não muda |
| Postgres decide quem está ocupado | Trava no Redis | Perder o Redis não pode dar dois pedidos a um entregador |
| Gateway sem grupo e sem banco | Um grupo por instância, ou projeção no Redis | Não deixa grupos órfãos, e o Kafka refaz o estado |
| Gateway também lê `deliveries` | Aviso pelo Redis Pub/Sub | O Pub/Sub perde mensagem, e o aviso é um critério do marco |
| Stream nos dois sentidos | Entregador consulta a cada poucos segundos | Uma conexão só, e a entrega chega em cerca de 1 s |
| `fetch` com cabeçalho | `EventSource` com token na URL ou cookie | O token não vai para logs, como nas outras rotas |
| Leaflet | MapLibre GL | Um marcador não precisa de WebGL, e o DOM é fácil de testar |
| Token de cliente continua com a `audience` `larica`, e o de entregador usa `larica-driver` | Renomear a do cliente para `larica-customer` | Os tokens já emitidos continuam valendo. Token sem `audience` é recusado, como antes |

## Do agente, do plano de carga e caos

| Decisão | Alternativa descartada | Motivo |
| --- | --- | --- |
| Smoke no CI sem limite de latência | Cobrar p95 no CI | A máquina compartilhada varia, e o teste ficaria instável |
| Carga de entregadores pelo simulador, clientes pelo k6 | k6 também com gRPC | O PRD prova o ping com o simulador, que já segue rotas e confirma entregas |
| Verificador em Go, separado dos testes | Consultas soltas no roteiro | O mesmo código julga qualquer ambiente |
| O verificador lê os bancos de dois serviços | Contar só pela API | A cobrança só aparece no Payment. É ferramenta de teste, não serviço, e só abre transação de leitura |
| Caos com pedidos gerados em Go | Caos dependendo do k6 | As tarefas 4 e 6 andam em paralelo, e o teste sabe o ID de cada pedido aceito |
| `make chaos` fora do CI | Um job a mais em cada PR | Leva quase 20 minutos, e o plano não pede |
| Sem exigir um aviso por pedido quando os pings param (Postgres, Redis, `delivery` e `simulator` fora) | Exigir sempre | Um aviso se perde sem os pings, e o teste ficaria instável |

## Do agente, do plano do produto completo

| Decisão | Alternativa descartada | Motivo |
| --- | --- | --- |
| Cotação em uma chamada; itens ausentes não vêm na resposta | Erro com detalhes por item | O Order distingue os casos sem interpretar mensagens de erro |
| Token `larica-service` no gRPC interno | Porta sem autenticação | Reaproveita o `rpc.Serve`, e nenhum método fica aberto |
| Cada restaurante cadastra a si mesmo, pelo `subject` do token | Papel de administrador | Não há cadastro de usuários no projeto |
| Leitura do cardápio pública | Exigir token de cliente | Não há dado pessoal |
| Cardápio de demonstração em migração | Script de carga | `make up` continua bastando, com os mesmos IDs das rotas do simulador |
| Resposta automática pelo mesmo caminho do HTTP | Responder dentro do consumidor, como o stub | Um só código para estado, prazo e corrida |
| Aviso gravado pelo consumidor e enviado por outro laço | Chamar o provedor no consumidor | Provedor lento não trava a partição |
| Provedor simulado em log | Mailpit e e-mail de teste | O sistema não tem e-mail de ninguém, e não entra serviço novo |
| Página chama as APIs com CORS | `realtime` como proxy | Proxy criaria outra chamada síncrona entre serviços |
| Laços acordados depois do commit, no mesmo processo (relay, busca de entregador, resposta automática, envio de avisos) | `LISTEN/NOTIFY`, ou só intervalos menores | A espera some sem consulta extra quando não há trabalho. O sinal é só uma dica: o intervalo continua de garantia |
| Partição que passa de 2 s num lote é pausada, e o consumidor segue com as outras | Esperar todas as partições antes do próximo poll, como antes, ou pausar e retomar toda partição a cada lote | Um evento que só repete trava só a partição dele. Pausar sempre somaria a espera do fetch a todo lote; a partição que volta espera até 500 ms (`fetch.max.wait`) |

## Do agente, do visual da página

| Decisão | Alternativa descartada | Motivo |
| --- | --- | --- |
| Instrument Serif e Geist copiadas no repositório, e a CSP ganha `font-src 'self'` | Fontes do sistema, ou um CDN de fontes | O título com serifa é parte do visual pedido pelo autor. Um CDN abriria a CSP para outra origem |
| Marfim, preto e um verde-escuro, sem gradiente; o mapa fica em tons de cinza | Manter o laranja | O autor achou o laranja com gradiente feio e pediu um visual limpo |


## Do agente, do limite de pedidos

| Decisão | Alternativa descartada | Motivo |
| --- | --- | --- |
| Cada cliente cria 5 pedidos por segundo, depois de uma rajada de 30 (`ORDER_RATE_LIMIT`); o resto recebe `429` | Contar no Redis, para o limite valer entre instâncias | O Order não usa Redis, e um limite por instância já barra um cliente em laço |
| Na carga do k6, cada usuário virtual é um cliente | Desligar o limite para medir | A carga de verdade vem de muitos clientes, e a medição passa pelo mesmo caminho |

## Do agente, da carga a 100 pedidos/s

| Decisão | Alternativa descartada | Motivo |
| --- | --- | --- |
| O consumidor aplica até 4 pedidos de uma partição ao mesmo tempo (16 eventos por serviço); os eventos de um pedido seguem em ordem, e o offset só avança sobre o que terminou sem buraco | Mais partições nos tópicos; ou um lote de eventos por transação | Um evento por vez, cada partição andava no ritmo das idas ao Postgres e a fila crescia. Partições exigiriam recriar os tópicos, e o lote mistura a falha de um pedido com a dos outros |
| O `restaurant` responde até 4 pedidos ao mesmo tempo | Um por vez | Uma resposta por vez não acompanha 100 pedidos/s |
| O Postgres do Compose aceita 200 conexões | Limitar os pools de cada serviço | Os pools crescem com as CPUs da máquina, e somados passam de 100 |
| Os degraus de pedidos usam 40 entregadores por pedido/s | Manter 30 | Pelas ruas gravadas uma entrega leva uns 28 s: com 30, os pedidos esperam entregador e a carga mede a frota simulada |

