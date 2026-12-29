{{- define "larica.application" -}}
{{- $app := .app -}}
---
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: {{ .name }}
  namespace: argocd
  finalizers: [resources-finalizer.argocd.argoproj.io]
spec:
  project: default
  destination:
    server: https://kubernetes.default.svc
    namespace: {{ $app.namespace }}
  source:
    {{- if $app.chart }}
    repoURL: {{ $app.repoURL }}
    chart: {{ $app.chart }}
    targetRevision: {{ $app.version }}
    {{- else }}
    repoURL: {{ $app.repoURL | default .root.Values.repoURL }}
    path: {{ $app.path }}
    targetRevision: {{ $app.version | default .root.Values.revision }}
    {{- end }}
    {{- if $app.include }}
    directory:
      include: {{ $app.include }}
    {{- else }}
    helm:
      releaseName: {{ .name }}
      {{- with $app.valueFiles }}
      valueFiles:
        {{- toYaml . | nindent 8 }}
      {{- end }}
      {{- with $app.values }}
      valuesObject:
        {{- toYaml . | nindent 8 }}
      {{- end }}
    {{- end }}
  syncPolicy:
    # What is changed by hand in the cluster is put back.
    automated:
      prune: true
      selfHeal: true
    syncOptions:
      - CreateNamespace=true
      # The CRDs of Prometheus do not fit in the annotation of a client apply.
      - ServerSideApply=true
      # A custom resource can be listed before its CRD is installed.
      - SkipDryRunOnMissingResource=true
    # There is no order between the applications: each one tries again until
    # what it needs is there.
    retry:
      limit: 30
      backoff:
        duration: 10s
        factor: 2
        maxDuration: 1m
{{- end }}
