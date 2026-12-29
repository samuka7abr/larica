# Roteiro do M4 no cluster do autor

Carga e caos no EKS, depois que a infraestrutura (outro repositório) criou o cluster e o Argo CD instalou o larica (`docs/PLATAFORMA.md`, GitOps). Tudo aqui é rodado pelo autor, na raiz deste repositório, com `kubectl`, `jq` e o contexto apontando para o cluster. Termina em [destruir o ambiente](#6-destruir-o-ambiente).

## 0. Antes de instalar

Para medir com mais de um broker, adicione a `deploy/environments/eks/gitops.yaml`, em `apps`, **antes** da instalação (o fator de réplica de um tópico já criado não muda sozinho):

```yaml
  kafka:
    values:
      brokers: 3
```

## 1. Preparar

```sh
kubectl config current-context        # confira que é o cluster certo
kubectl -n argocd get applications    # todas Synced e Healthy
export TAG=$(sed -n 's/^ *tag: *//p' deploy/environments/image.yaml)
kubectl -n larica create configmap k6-scripts --from-file=test/load/orders.js
```

O Argo CD desfaz mudanças manuais. Desligue só a aplicação raiz, e mude as outras por parâmetros, que ele mesmo aplica:

```sh
kubectl -n argocd patch application larica --type merge -p '{"spec":{"syncPolicy":{"automated":null}}}'

# uso: param <aplicação> <chave> <valor> [<chave> <valor>]...
param() {
  app=$1; shift
  list=$(printf '%s\n' "$@" | jq -Rn '[inputs] | [range(0; length; 2) as $i | {name: .[$i], value: .[$i+1], forceString: true}]')
  kubectl -n argocd patch application "$app" --type merge -p "{\"spec\":{\"source\":{\"helm\":{\"parameters\":$list}}}}"
}

# No compose, delivery e realtime passaram do limite de 128 MiB do chart, e o
# simulator também, com 5.000 entregadores (docs/CARGA.md).
for app in delivery realtime; do param $app common.replicas 2 common.resources.limits.memory 512Mi; done
for app in order payment restaurant notification; do param $app common.replicas 2; done
```

## 2. Carga

```sh
# uso: load <pedidos por segundo> <duração>
load() {
  kubectl -n larica delete job k6 invariants --ignore-not-found
  kubectl -n larica create secret generic cluster-tests --dry-run=client -o yaml \
    --from-literal=BASE_URL=http://order:8080 --from-literal=TRACKING_URL=http://realtime:8080 \
    --from-literal=RATE=$1 --from-literal=DURATION=$2 \
    --from-literal=KAFKA_BROKERS=larica-kafka-bootstrap:9092 \
    --from-literal=SINCE=$(date -u +%Y-%m-%dT%H:%M:%SZ) | kubectl apply -f -
  kubectl -n larica apply -f deploy/cluster-tests/k6.yaml
}
# Depois que a carga acabou: espera até 5 minutos tudo se resolver.
verify() {
  kubectl -n larica wait job/k6 --for=jsonpath='{.status.conditions[0].status}'=True --timeout=20m
  kubectl -n larica logs job/k6 | tee -a k6.log
  sed "s/IMAGE_TAG/$TAG/" deploy/cluster-tests/invariants.yaml | kubectl -n larica apply -f -
  kubectl -n larica wait job/invariants --for=jsonpath='{.status.conditions[0].status}'=True --timeout=6m
  kubectl -n larica logs job/invariants
  kubectl -n larica get job invariants -o jsonpath='{.status.succeeded}{"\n"}'  # 1 = nada violado
}
# uso: drivers <quantidade>
drivers() {
  param simulator common.env.SIM_DRIVERS $1 common.env.SIM_SPEEDUP 40 common.env.SIM_PING_INTERVAL 4s \
    common.resources.limits.memory 512Mi
  kubectl -n larica rollout status deployment/simulator
}
```

Degraus de pedidos (30 entregadores por pedido/s) e depois de entregadores, parando no primeiro que violar um limite:

```sh
for rate in 10 25 50 100; do drivers $((rate * 30)); load $rate 3m; verify; done
for n in 100 500 1000 2500 5000; do drivers $n; load 3 3m; verify; done
```

O k6 sai com erro, e o Job fica `Failed`, se um limite for violado. O verificador roda dentro do cluster porque o banco não é acessível de fora.

## 3. O que olhar

```sh
kubectl -n monitoring port-forward svc/monitoring-grafana 3000:80   # usuário e senha no Secret grafana-admin
kubectl -n larica top pods
```

| Painel | O que olhar | O que anotar por degrau |
| --- | --- | --- |
| larica: Consumer lag | Sobe e volta, ou só sobe | Maior lag, grupo e tópico |
| larica: Saga duration | p95 por estado final | p95 de `delivered` |
| larica: Compensation rate | Perto de zero sem falha injetada | Valor |
| larica: Dead letters | Vazio | Tópico, se houver |
| realtime: Ping to customer | p99 abaixo de 1 s (não inclui a rede do cliente) | p99 |
| realtime: Connected | Igual ao número de entregadores | Conectados e clientes |
| realtime: Pings by result | Sem erros em volume | Resultados diferentes de aceito |
| realtime: Time to assign, Oldest open order | Não crescem sem parar | p95 e a maior idade |

Anote também o resumo do k6 (p95 de `POST /orders`, erros, sem estado final), o maior uso de CPU e RAM por pod, as conexões no banco e os reinícios (`kubectl -n larica get pods`).

Para ler uma DLQ, se o painel acusar:

```sh
kubectl -n larica exec larica-broker-0 -- bin/kafka-console-consumer.sh --bootstrap-server localhost:9092 \
  --topic orders.payment.dlq --from-beginning --timeout-ms 10000 --property print.headers=true
```

## 4. Caos

Cada falha é injetada no meio de uma carga (`drivers 750; load 25 5m`), e termina em `verify`.

**Matar o pod que publica o outbox** (repita com `payment`, `restaurant` e `delivery`):

```sh
URL=$(kubectl -n larica get secret order -o jsonpath='{.data.DATABASE_URL}' | base64 -d)
IP=$(kubectl -n larica run psql --rm -i --quiet --restart=Never --image=postgres:17-alpine -- psql "$URL" -Atc \
  "select host(a.client_addr) from pg_locks l join pg_stat_activity a using (pid) where l.locktype = 'advisory' and l.objid = 7266001 and l.granted and a.datname = current_database()")
POD=$(kubectl -n larica get pods -l app.kubernetes.io/name=order -o jsonpath="{.items[?(@.status.podIP=='$IP')].metadata.name}")
kubectl -n larica delete pod "$POD" --force --grace-period 0
```

Esperado: a outra réplica assume em segundos. Desfazer: nada, o Deployment repõe o pod.

**Drenar um nó:**

```sh
NODE=$(kubectl -n larica get pod -l app.kubernetes.io/name=order -o jsonpath='{.items[0].spec.nodeName}')
kubectl drain "$NODE" --ignore-daemonsets --delete-emptydir-data
kubectl uncordon "$NODE"                                 # desfaz
```

Esperado: o PDB segura uma réplica de cada serviço e nenhum pedido se perde.

**Apagar o Kafka:** `kubectl -n larica delete pod larica-broker-0`. Esperado: o volume volta, os eventos ficam no outbox e saem depois. Desfazer: nada.

**Reiniciar o banco:** pelo console ou pela ferramenta da infraestrutura (o banco não é um pod). Esperado: a API responde erro por instantes, e o que foi aceito não se perde.

**Reiniciar todos os serviços em sequência:**

```sh
for d in order payment restaurant delivery notification realtime; do
  kubectl -n larica rollout restart deployment/$d && kubectl -n larica rollout status deployment/$d
done
```

## 5. Guardar e voltar ao normal

Preencha "Cluster do autor" em `docs/CARGA.md` com o que foi anotado, a máquina, o `$TAG` e os comandos, e guarde o `k6.log` e prints dos painéis em `test/load/results/<data>-eks/`.

```sh
for app in order payment restaurant delivery notification realtime simulator; do
  kubectl -n argocd patch application $app --type json -p '[{"op":"remove","path":"/spec/source/helm/parameters"}]'
done
kubectl apply -f deploy/environments/eks/root.yaml       # religa a sincronização
kubectl -n larica delete job/k6 job/invariants secret/cluster-tests configmap/k6-scripts
```

## 6. Destruir o ambiente

Antes da infraestrutura, apague o que o cluster criou na nuvem por conta própria (load balancer e discos), senão ficam cobrando:

```sh
kubectl -n argocd patch application larica --type merge -p '{"spec":{"syncPolicy":{"automated":null}}}'
kubectl -n argocd delete application gateway kafka   # o finalizer apaga o Gateway e o Kafka juntos
kubectl -n larica delete pvc --all
kubectl get svc -A | grep LoadBalancer      # nada deve sobrar
kubectl get pv                              # nada deve sobrar
```

Depois, destrua o ambiente pelo repositório da infraestrutura e confira no console que não sobraram cluster, banco, Redis, load balancers, volumes nem NAT.
