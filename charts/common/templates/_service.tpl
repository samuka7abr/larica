{{/* Everything a service needs in the cluster. The only entry point. */}}
{{- define "common.service" -}}
{{ include "common.deployment" . }}
{{- /* A budget for one replica would block the drain of its node. */}}
{{- if ge (int .Values.common.replicas) 2 }}
---
{{ include "common.disruptionBudget" . }}
{{- end }}
{{- if or .Values.common.api.enabled .Values.common.grpc.enabled }}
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

{{/* Has the ports of the APIs. The one of the metrics is in no Service. */}}
{{- define "common.api" -}}
apiVersion: v1
kind: Service
metadata:
  {{- include "common.metadata" . | nindent 2 }}
spec:
  selector:
    {{- include "common.selector" . | nindent 4 }}
  ports:
    {{- if .Values.common.api.enabled }}
    - name: http
      port: 8080
      targetPort: http
    {{- end }}
    {{- if .Values.common.grpc.enabled }}
    - name: grpc
      port: 9090
      targetPort: grpc
    {{- end }}
{{- end }}

{{/*
One pod at a time leaves in a drain. A pod that is not ready can always be
evicted, so a broken service does not hold the node.
*/}}
{{- define "common.disruptionBudget" -}}
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  {{- include "common.metadata" . | nindent 2 }}
spec:
  maxUnavailable: 1
  unhealthyPodEvictionPolicy: AlwaysAllow
  selector:
    matchLabels:
      {{- include "common.selector" . | nindent 6 }}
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
