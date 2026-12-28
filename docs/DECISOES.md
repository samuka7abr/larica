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
| 28/12/2026 | O Prometheus acha os pods por `PodMonitor`, desligado por padrão | `ServiceMonitor` com um segundo `Service` | A porta de métricas não aparece em nenhum `Service` |
| 28/12/2026 | Liveness e readiness não verificam Postgres nem Kafka | Falhar o probe quando a dependência cai | Reiniciar o pod não traz a dependência de volta, e todas as réplicas sairiam do ar juntas |
| 28/12/2026 | Charts sem `PodDisruptionBudget` e sem regra de espalhamento | Incluir os dois desde já | Com uma réplica não têm efeito. Voltam com o teste de caos (M4) |
| 28/12/2026 | kubeconform valida os manifestos contra os schemas do Kubernetes | Só `helm lint` | O lint não acusa um campo com nome errado |
| 28/12/2026 | O `kubectl` usado é o que já vem dentro do nó do kind | Exigir o `kubectl` instalado | Nada a instalar, e a versão é sempre a do cluster |
| 28/12/2026 | O cluster kind tem um kubeconfig próprio, em `bin/` | Usar o `~/.kube/config` | Nenhum comando alcança outro cluster por engano |
| 28/12/2026 | Kafka 4.4.0 no Kubernetes, e 4.1.0 no Compose | A mesma versão nos dois | O Strimzi 1.4 não aceita a 4.1. Falta subir a do Compose |
| 28/12/2026 | A lista de tópicos fica em `deploy/kafka/topics.txt`, lida pelo Compose e pelo Strimzi | Uma lista em cada lugar | Um tópico novo não é esquecido em um dos dois |
| 28/12/2026 | Postgres em um chart simples, só para cluster descartável | Um operador de Postgres | Em um ambiente real, o banco é da infraestrutura |
