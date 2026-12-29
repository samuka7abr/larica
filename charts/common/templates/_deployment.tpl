{{- define "common.deployment" -}}
{{- $values := .Values.common -}}
apiVersion: apps/v1
kind: Deployment
metadata:
  {{- include "common.metadata" . | nindent 2 }}
spec:
  replicas: {{ $values.replicas }}
  selector:
    matchLabels:
      {{- include "common.selector" . | nindent 6 }}
  template:
    metadata:
      labels:
        {{- include "common.selector" . | nindent 8 }}
        app.kubernetes.io/part-of: larica
    spec:
      automountServiceAccountToken: false
      # preStop, up to 10 s to finish the requests and 3 s to send the spans.
      terminationGracePeriodSeconds: 30
      securityContext:
        runAsNonRoot: true
        seccompProfile:
          type: RuntimeDefault
      # Only a preference, so a cluster with one node still runs every replica.
      # By revision, so that the pods of a rollout end up spread too.
      topologySpreadConstraints:
        {{- range list "kubernetes.io/hostname" "topology.kubernetes.io/zone" }}
        - maxSkew: 1
          topologyKey: {{ . }}
          whenUnsatisfiable: ScheduleAnyway
          labelSelector:
            matchLabels:
              {{- include "common.selector" $ | nindent 14 }}
          matchLabelKeys: [pod-template-hash]
        {{- end }}
      containers:
        - name: {{ .Chart.Name }}
          image: "{{ $values.image.repository }}:{{ $values.image.tag }}"
          env:
            {{- if $values.kafka.enabled }}
            - name: KAFKA_BROKERS
              value: {{ $values.kafka.brokers | quote }}
            {{- end }}
            - name: METRICS_ADDR
              value: ":9100"
            {{- if $values.api.enabled }}
            - name: HTTP_ADDR
              value: ":8080"
            {{- end }}
            {{- if $values.grpc.enabled }}
            - name: GRPC_ADDR
              value: ":9090"
            {{- end }}
            {{- with $values.tracing.endpoint }}
            - name: OTEL_EXPORTER_OTLP_ENDPOINT
              value: {{ . | quote }}
            {{- end }}
            {{- range $name, $value := $values.env }}
            - name: {{ $name }}
              value: {{ $value | quote }}
            {{- end }}
            {{- range $name, $secret := $values.secrets }}
            - name: {{ $name }}
              valueFrom:
                secretKeyRef:
                  name: {{ $secret.name }}
                  key: {{ $secret.key }}
            {{- end }}
          ports:
            - name: metrics
              containerPort: 9100
            {{- if $values.api.enabled }}
            - name: http
              containerPort: 8080
            {{- end }}
            {{- if $values.grpc.enabled }}
            - name: grpc
              containerPort: 9090
            {{- end }}
          # Only says that the process answers. Postgres and Kafka are left out
          # on purpose: a restart does not bring them back, and the service
          # already retries by itself.
          livenessProbe:
            httpGet:
              path: /healthz
              port: metrics
          # Fails until the service has started and once it begins to stop.
          readinessProbe:
            httpGet:
              path: /readyz
              port: metrics
            periodSeconds: 5
          {{- if $values.api.enabled }}
          lifecycle:
            preStop:
              # Requests still arrive until every node knows that the pod left.
              sleep:
                seconds: 5
          {{- end }}
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop: [ALL]
          resources:
            {{- toYaml $values.resources | nindent 12 }}
{{- end }}
