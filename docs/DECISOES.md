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
| 28/12/2026 | Liveness e readiness não verificam Postgres nem Kafka | Falhar o probe quando a dependência cai | Reiniciar o pod não traz a dependência de volta, e todas as réplicas sairiam do ar juntas |
| 28/12/2026 | Charts sem `PodDisruptionBudget` e sem regra de espalhamento | Incluir os dois desde já | Com uma réplica não têm efeito. Voltam com o teste de caos (M4) |
| 28/12/2026 | kubeconform valida os manifestos contra os schemas do Kubernetes | Só `helm lint` | O lint não acusa um campo com nome errado |
| 28/12/2026 | O `kubectl` usado é o que já vem dentro do nó do kind | Exigir o `kubectl` instalado | Nada a instalar, e a versão é sempre a do cluster |
| 28/12/2026 | O cluster kind tem um kubeconfig próprio, em `bin/` | Usar o `~/.kube/config` | Nenhum comando alcança outro cluster por engano |
| 28/12/2026 | Kafka 4.4.0 no Kubernetes, e 4.1.0 no Compose | A mesma versão nos dois | O Strimzi 1.4 não aceita a 4.1. Falta subir a do Compose |
| 28/12/2026 | A lista de tópicos fica em `deploy/kafka/topics.txt`, lida pelo Compose e pelo Strimzi | Uma lista em cada lugar | Um tópico novo não é esquecido em um dos dois |
| 28/12/2026 | Postgres em um chart simples, só para cluster descartável | Um operador de Postgres | Em um ambiente real, o banco é da infraestrutura |
| 28/12/2026 | Requests e limites dos serviços vêm do consumo medido no kind: 32 MiB e 50m pedidos, 128 MiB e 1 CPU de limite | Manter o chute inicial (64 MiB, 500m) | O pico medido fica bem abaixo, e o limite de 500m seguraria o Order sob carga |
| 28/12/2026 | Entregador atribuído depois do prazo do `preparing`, mas antes de o Order expirar o pedido, é aceito | Ignorar, como o aceite atrasado do restaurante | O Delivery não conhece esse prazo, e um entregador achado vale mais que um estorno |
| 28/12/2026 | A migração dá 10 minutos aos pedidos que já estavam em `preparing` | Vencer na hora, como na migração dos primeiros prazos | Pedido em andamento durante a atualização não é estornado à toa |
| 28/12/2026 | As decisões do M3 ficam na tabela de `docs/M3.md`; aqui entram só as que surgiram ao implementar | Repetir tudo aqui | Uma fonte só para cada decisão |
| 28/12/2026 | Redis sem persistência e sem porta publicada na máquina | Volume e porta 6379 aberta | Só guarda a última posição, que pode ser perdida. `docker compose exec redis redis-cli` resolve a inspeção |
| 28/12/2026 | O serviço sobe mesmo com o Redis fora | Exigir resposta ao iniciar, como no Postgres | A verdade fica no Postgres, e o Redis é só um índice |
| 28/12/2026 | Entregador que perde o prazo da coleta vai para o fim da fila daquela entrega | Excluir para sempre | Se ele for o único por perto, o pedido ficaria preso |
| 28/12/2026 | O prazo da busca conta do `occurred_at` do pedido de entrega | Contar de quando a mensagem foi lida | Atraso no Kafka não estica a espera do cliente |
| 28/12/2026 | Streams gRPC terminam assim que o serviço começa a parar | Esperar por eles | Gastariam os 10 s de parada em todo deploy. O entregador reconecta em outra instância |
| 28/12/2026 | Sem health service do gRPC | Incluir o padrão | `/healthz` e `/readyz` já respondem na porta de métricas, e seria um método sem token |
| 28/12/2026 | O trace é aberto por um painel próprio no Grafana (`/d/larica-traces`) | Explore, ou dar papel de Editor ao acesso anônimo | O visitante anônimo não tem Explore, e o acesso continua só de leitura |
