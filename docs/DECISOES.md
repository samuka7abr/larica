# Decisões tomadas durante o desenvolvimento

Registro curto do que foi decidido sem estar no PRD, para o autor auditar. Não substitui os ADRs, que o autor escreve à mão.

## Do autor

| Data | Decisão |
| --- | --- |
| 28/12/2026 | O Terraform fica em outro repositório. O `larica` é o caso que valida aquela infraestrutura |
| 28/12/2026 | O agente decide o que o PRD não cobre e registra aqui. Nos `.proto`, só mudança compatível |
| 28/12/2026 | O agente faz o merge dos PRs com CI verde, e o autor audita depois |
| 28/12/2026 | Com o M2 validado no kind, o trabalho segue para o M3 e o M5 sem esperar o EKS |
| 28/12/2026 | Alerta de orçamento de US$ 20 por mês, a criar no repositório de infraestrutura |

## Do agente

| Data | Decisão | Alternativa descartada | Motivo |
| --- | --- | --- | --- |
| 28/12/2026 | Grafana Tempo guarda os traces | Jaeger | Fica no mesmo Grafana das métricas |
| 28/12/2026 | Trivy procura vulnerabilidades nas imagens | Varredura do registry | Bloqueia antes de publicar |
| 28/12/2026 | Imagens no GHCR | ECR | O CI não precisa de acesso à AWS, e o repositório continua independente da infraestrutura |
| 28/12/2026 | O CI grava a tag nova nos valores do GitOps | Argo CD Image Updater | O histórico do Git mostra cada versão, sem mais um componente. O commit sai com a identidade do autor |
| 28/12/2026 | Charts e manifestos do Argo CD ficam aqui; o cluster e o que é da AWS, no outro repositório | Tudo de GitOps no outro repositório | A aplicação pode ser testada inteira no kind |
| 28/12/2026 | Só vulnerabilidade crítica com correção publicada bloqueia a imagem | Bloquear também as sem correção | Sem versão para atualizar, a `main` ficaria parada sem nada a fazer |
| 28/12/2026 | O CI publica o mesmo arquivo de imagem que foi varrido, em `linux/amd64` e `linux/arm64` | Reconstruir no job de publicação | O digest publicado é o que passou na varredura, e o job com permissão de escrita não executa código de terceiros |
| 28/12/2026 | O Prometheus acha os pods por `PodMonitor`, desligado por padrão | `ServiceMonitor` com um segundo `Service` | A porta de métricas não aparece em nenhum `Service` |
| 29/12/2026 | O `order` abre pelo menos 12 conexões com o banco; `pool_max_conns` na URL continua mandando | Aumentar o pool de todos os serviços | Na carga de 100 pedidos/s só o `order` ganhou com isso; com o pool maior em todos, os consumidores dos outros atrasaram mais |
| 28/12/2026 | Liveness e readiness não verificam Postgres nem Kafka | Falhar o probe quando a dependência cai | Reiniciar o pod não traz a dependência de volta, e todas as réplicas sairiam do ar juntas |
| 28/12/2026 | Charts sem `PodDisruptionBudget` com uma réplica; com duas ou mais, PDB com `maxUnavailable: 1` e espalhamento por nó e zona | PDB sempre, ou só no teste de caos | Com uma réplica o PDB travaria o dreno do nó. Mudou no M4, tarefa 3 |
| 28/12/2026 | kubeconform valida os manifestos contra os schemas do Kubernetes | Só `helm lint` | O lint não acusa um campo com nome errado |
| 28/12/2026 | O `kubectl` usado é o que já vem dentro do nó do kind | Exigir o `kubectl` instalado | Nada a instalar, e a versão é sempre a do cluster |
| 28/12/2026 | O cluster kind tem um kubeconfig próprio, em `bin/` | Usar o `~/.kube/config` | Nenhum comando alcança outro cluster por engano |
| 28/12/2026 | Kafka 4.4.0 no Kubernetes, e 4.1.0 no Compose | A mesma versão nos dois | O Strimzi 1.4 não aceita a 4.1. Falta subir a do Compose |
| 28/12/2026 | A lista de tópicos fica em `deploy/kafka/topics.txt`, lida pelo Compose e pelo Strimzi | Uma lista em cada lugar | Um tópico novo não é esquecido em um dos dois |
| 28/12/2026 | Postgres em um chart simples, só para cluster descartável | Um operador de Postgres | Em um ambiente real, o banco é da infraestrutura |
| 28/12/2026 | Requests e limites dos serviços vêm do consumo medido no kind: 32 MiB e 50m pedidos, 128 MiB e 1 CPU de limite | Manter o chute inicial (64 MiB, 500m) | O pico medido fica bem abaixo, e o limite de 500m seguraria o Order sob carga |
| 28/12/2026 | Entregador atribuído depois do prazo do `preparing`, mas antes de o Order expirar o pedido, é aceito | Ignorar, como o aceite atrasado do restaurante | O Delivery não conhece esse prazo, e um entregador achado vale mais que um estorno |
| 28/12/2026 | A migração dá 10 minutos aos pedidos que já estavam em `preparing` | Vencer na hora, como na migração dos primeiros prazos | Pedido em andamento durante a atualização não é estornado à toa |
| 28/12/2026 | As decisões de cada plano ficam na tabela de `docs/M3.md`, `docs/M4.md` e `docs/M5.md`; aqui entram só as que surgiram ao implementar | Repetir tudo aqui | Uma fonte só para cada decisão |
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
| 28/12/2026 | Rotas do simulador gravadas no repositório, hoje sintéticas, com `make routes` para gravar as reais | Consultar o OSRM durante a execução | A demo roda sem internet. O servidor do OSRM não é acessível no ambiente do agente |
| 28/12/2026 | O simulador repete as coordenadas do catálogo, e um teste confere que são iguais | Importar o catálogo do Order | Um serviço não importa `internal/` de outro |
| 28/12/2026 | O simulador abre no máximo 50 entregadores por conexão | 100, o limite usual de chamadas simultâneas | Com a conexão cheia de streams, a confirmação de coleta esperaria para sempre |
| 28/12/2026 | Traces guardados por 14 dias no compose | Sem limite | O volume local não cresce para sempre |
| 28/12/2026 | O `docs/PLATAFORMA.md` é conferido por teste contra o código e os charts | Revisão manual | O contrato com a infraestrutura não fica para trás |
| 28/12/2026 | Os blocos do mapa são pedidos com `referrerPolicy: origin` | Nenhum `Referer` | A política de uso do OpenStreetMap exige `Referer`; só a origem é enviada |
| 28/12/2026 | O teste da página roda o handler Go real atrás de um proxy em Node | Servir os arquivos pelo Node | A política e o template não divergem do serviço. O job precisa de Go e Node |
| 28/12/2026 | Só o laço do hub do gateway fala com o Redis | Ler o Redis na requisição de cada cliente | O status não atrasa com o Redis fora, e a reconexão fica num lugar só |
| 28/12/2026 | Posição lida da chave do Redis não entra na métrica de latência | Medir todo envio | Ela pode ter até 60 s e não mede a entrega de um ping |
| 28/12/2026 | `make token` com `DRIVER` e `RESTAURANT` juntos vale o `DRIVER` | Recusar a combinação | Segue a regra que já valia entre `DRIVER` e `CUSTOMER` |
| 28/12/2026 | Espalhamento fixo no library chart, com `maxSkew: 1` | Configurar no `values.yaml` | Nenhum ambiente pede outra coisa |
| 29/12/2026 | Caos do kind num cluster próprio (`larica-chaos`), com portas diferentes e `make kind-chaos`, sobre o ambiente `kind` | Mudar o `make kind`, que ficaria mais pesado no CI | Só o caos precisa de três nós e de duas réplicas de tudo |
| 29/12/2026 | O verificador lê o Postgres e o Kafka do kind por `NodePort`, só neste cluster; o chart do Kafka ganhou `extraListeners`, vazio por padrão | Rodar o verificador dentro do cluster | A imagem do verificador só entra na tarefa 10 |
| 29/12/2026 | Duas réplicas de cada serviço, e uma do `simulator` | Dois simuladores | Dois simuladores fariam os mesmos entregadores |
| 29/12/2026 | Postgres, Kafka e Redis ficam no primeiro worker, com o segundo isolado enquanto eles sobem; o dreno é do segundo | `nodeSelector` nos charts | O volume local prende o banco ao nó, e os charts não mudam |
| 29/12/2026 | Depois de matar o pod que publica, vale qualquer outro pod assumir o lock: a outra réplica ou o substituto | Exigir a réplica que já existia | O `delete --force` ainda manda `SIGTERM`, e o substituto pode pedir o lock primeiro |
| 29/12/2026 | O caos do kind roda no CI só quando os arquivos dele mudam, ou à mão | Fora do CI, como o `make chaos` | O Kafka é do Strimzi, e o teste apodreceria sem ninguém ver |
| 29/12/2026 | No `kind`, o `delivery` aceita até 1.800 km/h, como no compose | Simulador mais lento | Com 150 km/h as posições eram recusadas e o aviso de chegada não saía |
| 29/12/2026 | O teste do seguidor lento espera a entrega terminar antes de ler o dele, com a mesma asserção | Repetir o job no CI, ou ler até chegar a posição 5 | O teste falhava por corrida dele mesmo, e ler em laço afrouxaria o que ele prova |
| 29/12/2026 | O teste do dreno põe as duas réplicas de cada serviço no worker drenado | Drenar como o agendador deixou | Só assim o PDB precisa recusar um despejo, e o teste falha se ele não recusar |
| 29/12/2026 | Antes do merge, o conjunto dos PRs revisados passa `make lint test charts` na máquina do agente; o e2e roda no CI de cada PR | Rodar o e2e na máquina do agente | O build das imagens não confia no proxy do ambiente do agente |
| 29/12/2026 | O kind ganha Redis, simulador e o gRPC do Delivery por manifestos simples já na troca do stub | Manter o stub no kind até a tarefa 13 | O `cmd/delivery` é um só, e sem eles o job `kind` pararia de entregar. A tarefa 13 troca por charts |
| 29/12/2026 | `DRIVER_SEARCH_TIMEOUT` (2 min) e `PICKUP_TIMEOUT` (15 min) configuram os prazos do Delivery | Constantes no código | O e2e testa o pedido sem entregador sem esperar 2 minutos |
| 29/12/2026 | No compose, 30 entregadores a 40 vezes a velocidade real, com ping a cada 1 s | Velocidade real | Um pedido chega em cerca de 20 s, dentro do prazo dos cenários que já existem |
| 29/12/2026 | No cardápio por HTTP, campo ausente (`latitude`, `longitude`, `available`) é recusado com 422 | Assumir zero ou `false` | Um campo esquecido tiraria o item do ar ou mudaria o restaurante de lugar |
| 29/12/2026 | `GET /restaurants` devolve um objeto `{"restaurants": [...]}`, e os `PUT` devolvem 200 com o que foi salvo | Lista solta e 204 | A resposta pode ganhar campos sem quebrar quem lê |
| 29/12/2026 | O teste do `PLATAFORMA.md` ignora `cmd/invariants`, `cmd/routes` e `cmd/token` | Documentar os três | Só rodam na máquina ou no teste, nunca no cluster |
| 29/12/2026 | O contrato já descreve o `realtime`, o `simulator` e o Redis, ainda sem chart | Esperar os charts (M3, tarefa 13) | O teste exige os nomes do que o código usa, e quem monta o cluster precisa saber antes |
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
| 29/12/2026 | A biblioteca de charts ganha `kafka.enabled`, desligado no `simulator` | Chart do `simulator` sem a biblioteca | Ele não usa Kafka, e o resto (segurança, probes, recursos) é igual |
| 29/12/2026 | No kind, o `realtime` abre em `localhost:8082` por NodePort | Esperar o Envoy (M2, tarefa 8) | O teste acompanha um pedido no cluster sem depender da entrada |
| 29/12/2026 | A tag fica em um só arquivo, `deploy/environments/image.yaml`, escrito na `main` pelo job `release` depois da publicação; uma execução atrasada não volta a versão | Uma tag por serviço ou por ambiente | Os quatro serviços saem do mesmo commit, e todos os ambientes seguem a `main` |
| 29/12/2026 | O dono do pedido é gravado mesmo quando o evento é velho demais para gerar aviso | Descartar o evento inteiro | Um `delivery.driver_nearby` recente ficaria esperando para sempre por um dono |
| 29/12/2026 | Argo CD com um chart de `Application` (app of apps); o ambiente escolhe o arquivo de valores e não há ordem entre as aplicações, cada uma repete até convergir | Ondas de sincronização, ou `ApplicationSet` | As ondas entre aplicações exigem um health check próprio no Argo CD |
| 29/12/2026 | Prometheus e Grafana vêm do `kube-prometheus-stack`, só com os dois ligados; o Tempo entra junto | Charts separados, sem operator | Os charts dos serviços já usam `PodMonitor`, e os painéis de traces já existiam |
| 29/12/2026 | No kind, os `Secret` são criados por `scripts/kind.sh` a partir do `.env`, fora do Git | Gerar no cluster com External Secrets | É o papel do gerenciador de segredos da plataforma, e nada sensível entra no Git |
| 29/12/2026 | No EKS, cada `Secret` vem de um segredo `larica/<nome>` do AWS Secrets Manager, um JSON com as chaves, por um `ClusterSecretStore` da infraestrutura | Um segredo por chave, ou o store criado aqui | O store precisa de permissão na AWS, que é da infraestrutura |
| 29/12/2026 | O Playwright com o sistema no ar tem config própria (`live.config.js`) e reinicia os serviços de dentro do teste | Misturar com os testes da página, que usam um gateway falso | `make web-test` continua rápido e sem Docker |
| 29/12/2026 | `make demo` deixa os entregadores a 4 vezes a velocidade real, e o teste da página a 6 | Os 40 vezes do compose | A 40 vezes, a corrida acaba antes de alguém abrir o link ou de um serviço reiniciar |
| 29/12/2026 | O link do `make demo` é o mesmo que o Playwright abre | O teste montar o próprio link | Se o `make demo` quebrar, o CI acusa |
| 29/12/2026 | O gateway lê a chave HS256 de um JWKS no `ConfigMap` `larica-jwks`, criado pela plataforma, e o Order continua validando o token | Trocar para chave assimétrica | O Envoy Gateway não lê o JWKS de um `Secret`, e trocar o algoritmo mexe em todos os serviços |
| 29/12/2026 | O gateway só roteia o prefixo `/orders`, e o kind deixa o `NodePort` do proxy em `localhost:8080` no lugar do `NodePort` do Order | Rotear tudo e bloquear `/healthz` | O que não tem rota não precisa de regra, e os testes passam pelo mesmo caminho de um cliente |
| 29/12/2026 | A cotação lê o cardápio inteiro do restaurante e filtra em memória; um item pedido duas vezes vem uma vez | Uma consulta só com os IDs pedidos | Reaproveita o caso de uso da leitura, e o cardápio é pequeno |
| 29/12/2026 | A resposta entra no trace pelo span do consumidor, gravado no `approvals` | O `traceparent` do evento do Order | Mantém na cadeia a passagem pelo restaurante, como o stub fazia |
| 29/12/2026 | Pedido de restaurante desconhecido é recusado com o motivo `closed` | `item_unavailable` | O contrato não tem um motivo próprio, e o problema não é um item |
| 29/12/2026 | Aceite já recusado continua `rejected` quando o pedido vai para `REFUNDING` | Marcar como `cancelled`, como os demais | O estorno é causado pela recusa, e repetir a recusa continua respondendo 200 |
| 29/12/2026 | O aceite confere o cardápio de novo; se um item saiu, o pedido é recusado e a chamada recebe o conflito | Conferir só quando o pedido chega | O item pode sair entre a chegada e o aceite, e o M5 manda recusar |
| 29/12/2026 | Recusar de novo com outro motivo é a mesma resposta, e vale o primeiro motivo | Tratar como resposta contrária (409) | O pedido já foi recusado, e o evento já saiu |
| 29/12/2026 | Cada conflito ao responder um pedido tem um código próprio no 409 | Um código só | Quem chama sabe se o prazo venceu, o pedido foi cancelado ou já tinha resposta |
| 29/12/2026 | A resposta automática olha um pedido por transação e, sem pedidos, volta a olhar em 200 ms | Lotes, ou um `LISTEN` do Postgres | É para a demonstração, e uma transação por pedido é a mais simples |
| 29/12/2026 | O envio de avisos reserva o pedido por 30 s e envia em até 20 s; as tentativas ficam na coluna `orders.attempts` | Manter a espera em memória | A espera de 1 s a 1 min vale entre instâncias e sobrevive a um reinício, e a reserva vence sozinha se a instância cair |
| 29/12/2026 | A library chart liga a porta gRPC por `common.grpc.enabled`, que define `GRPC_ADDR`, a porta do container e a do `Service` | `GRPC_ADDR` em `common.env` e um manifesto à parte, como no Delivery no kind | O Order precisa achar o Restaurant por nome no cluster, e o Delivery pode passar a usar a mesma chave na tarefa 13 do M3 |
| 29/12/2026 | O `restaurant` só fica pronto quando o HTTP e o gRPC aceitam conexões | Pronto ao abrir o primeiro | Quem chama um dos dois não pode receber tráfego recusado |
| 29/12/2026 | O `realtime` recebe `ORDER_API_URL` e `RESTAURANT_API_URL`, escreve as duas na página e as libera no `connect-src` | Endereços fixos no JavaScript | A porta e o host mudam com o ambiente, e a política de segurança continua fechada para o resto |
| 29/12/2026 | `WEB_ORIGIN` é uma origem só; o CORS libera `GET` e `POST`, sem credenciais, e vazio desliga | Lista de origens, ou `*` | A página é uma, e o token vai no cabeçalho, não em cookie |
| 29/12/2026 | A página faz o pedido quando o link traz só o token (`/tracking/#token=...`), e o endereço de entrega começa na Praça da Sé e se ajusta tocando no mapa | Tela de login, ou campos de latitude e longitude | Login está fora do M5, e ninguém digita coordenada |
| 29/12/2026 | A `Idempotency-Key` é guardada com o corpo do pedido e só muda quando o corpo muda | Uma chave nova a cada clique | Repetir depois de um erro ou de um reload não cria um segundo pedido |
| 29/12/2026 | No Envoy, os cardápios são uma rota pública (`GET` exato e por expressão regular) e o resto de `/restaurants` exige token de restaurante; o teste do gateway passa a listar as rotas esperadas | Uma rota só com token opcional | A borda continua recusando quem não tem token, e a precedência do Envoy Gateway põe o exato e a expressão antes do prefixo |
| 29/12/2026 | `make demo` imprime o link do cardápio na saída de erro, depois do link do pedido | Dois links na saída padrão | O teste da página usa a saída padrão como o link a abrir |
| 29/12/2026 | O gRPC dos entregadores entra pela mesma porta 80 do gateway, com `GRPCRoute` | Um listener só para gRPC, em outra porta | Um balanceador e um endereço; o Envoy distingue HTTP/2 sozinho |
| 29/12/2026 | A página `/tracking/` é pública e só o stream `/tracking/orders/{id}` exige token no gateway | Token também na página | O navegador não manda cabeçalho ao abrir um link, e o token fica no fragmento |
| 29/12/2026 | O `Service` `delivery` (porta 9090) vem do chart, e o `delivery-grpc` e o `realtime-node` do kind saem | Manter os `Service` aplicados à mão | O `simulator` passa a funcionar em qualquer ambiente, e o kind entra pelo gateway como um cliente |
| 29/12/2026 | O "merge na `main` chega ao cluster" é testado num repositório Git de teste, servido por HTTP pelo próprio teste, que o Argo CD passa a seguir | Commitar na `main` de verdade, ou só conferir que a tag do cluster é a do Git | O PR não pode escrever na `main`, e conferir a tag não mostra a troca de versão |
| 29/12/2026 | No teste, a imagem da versão nova é a que já roda, com a tag do commit novo posta no nó | Voltar para a imagem de um commit anterior | Um serviço novo não tem imagem antiga, e o teste quebraria sem motivo |
| 29/12/2026 | No kind, o Argo CD olha o Git a cada 15 s | Deixar o padrão de minutos | O teste esperaria o intervalo à toa; no EKS vale o padrão |
| 29/12/2026 | O job `e2e` pode levar até 45 min | Dividir o job em dois | Ele já leva 22 min; dividir só o smoke de carga tiraria cerca de 2 min e subiria o ambiente duas vezes |
| 29/12/2026 | Na malha, `strimzi` e `envoy-gateway-system` entram junto com o `larica` | Exceção por porta no `PeerAuthentication` | Uma exceção deixaria texto aberto passar, que é o que o modo estrito fecha |
| 29/12/2026 | A medição da malha roda no CI, só quando os arquivos dela mudam | Medir à mão e copiar os números | Fica um registro da execução, com os charts e o Strimzi reais |
| 29/12/2026 | Os Jobs do cluster são manifestos puros em `deploy/cluster-tests/`, e o teste do kind os aplica a cada PR | Um chart, ou aplicar uma vez à mão | Não há o que parametrizar além dos `Secret`, e o roteiro não envelhece sem o CI avisar |
| 29/12/2026 | Os cenários do `make e2e` são os mesmos arquivos no compose e no cluster; `E2E_CLUSTER` troca só o que eles fazem no sistema (o `kubectl` de dentro do nó) | Uma cópia dos cenários só para o cluster | Duas cópias divergem, e o critério é que os mesmos cenários passem |
| 29/12/2026 | No cluster, os cenários rodam no kind instalado pelo Argo CD, com a sincronização automática desligada antes e as imagens do commit em teste no lugar das publicadas | Rodar no kind do `make kind`, sem Argo CD nem monitoramento | Painéis e traces vêm das aplicações do Argo CD, e o PR precisa testar o código dele |
| 29/12/2026 | Os cenários no cluster são um job próprio no CI (`scenarios`) | Somar ao job `e2e` ou ao `gitops` | Os dois estourariam o tempo limite |
| 29/12/2026 | No kind, a página faz pedidos pela mesma origem do gateway (`localhost:8080`) | Liberar o preflight de CORS no Envoy | A entrada é uma só; uma página em outra origem continua recusada |
