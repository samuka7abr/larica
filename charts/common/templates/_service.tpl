{{/* Everything a service needs in the cluster. The only entry point. */}}
{{- define "common.service" -}}
{{ include "common.deployment" . }}
{{- if .Values.common.api.enabled }}
---
{{ include "common.api" . }}
{{- end }}
{{- if .Values.common.podMonitor.enabled }}
---
{{ include "common.podMonitor" . }}
{{- end }}
{{- end }}

{{- define "common.selector" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "common.metadata" -}}
name: {{ .Chart.Name }}
labels:
  {{- include "common.selector" . | nindent 2 }}
  app.kubernetes.io/part-of: larica
  app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/* Has only the public port. The one of the metrics is in no Service. */}}
{{- define "common.api" -}}
apiVersion: v1
kind: Service
metadata:
  {{- include "common.metadata" . | nindent 2 }}
spec:
  selector:
    {{- include "common.selector" . | nindent 4 }}
  ports:
    - name: http
      port: 8080
      targetPort: http
{{- end }}

{{/* Finds the pods by itself, so the metrics do not need a Service. */}}
{{- define "common.podMonitor" -}}
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata:
  {{- include "common.metadata" . | nindent 2 }}
spec:
  selector:
    matchLabels:
      {{- include "common.selector" . | nindent 6 }}
  podMetricsEndpoints:
    - port: metrics
{{- end }}
