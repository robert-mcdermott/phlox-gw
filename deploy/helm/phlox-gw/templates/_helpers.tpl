{{- define "phlox-gw.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "phlox-gw.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "phlox-gw.selectorLabels" -}}
app.kubernetes.io/name: {{ include "phlox-gw.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "phlox-gw.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "phlox-gw.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "phlox-gw.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "phlox-gw.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- default "default" .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{- define "phlox-gw.secretName" -}}
{{- default (include "phlox-gw.fullname" .) .Values.existingSecret -}}
{{- end -}}

{{- define "phlox-gw.usesPostgres" -}}
{{- if or (eq .Values.deploymentMode "single-postgres") (eq .Values.deploymentMode "cluster-postgres") -}}true{{- end -}}
{{- end -}}

{{- define "phlox-gw.isCluster" -}}
{{- if eq .Values.deploymentMode "cluster-postgres" -}}true{{- end -}}
{{- end -}}

{{/*
Whether the pod mounts a PersistentVolumeClaim at /data. Cluster pods use a
temporary volume, because several pods cannot share a ReadWriteOnce claim.
*/}}
{{- define "phlox-gw.usesClaim" -}}
{{- if and .Values.persistence.enabled (not (include "phlox-gw.isCluster" .)) -}}true{{- end -}}
{{- end -}}

{{- define "phlox-gw.claimName" -}}
{{- default (include "phlox-gw.fullname" .) .Values.persistence.existingClaim -}}
{{- end -}}

{{/*
Fails the render with a clear message when the values cannot produce a
working gateway.
*/}}
{{- define "phlox-gw.validate" -}}
{{- $modes := list "single-sqlite" "single-postgres" "cluster-postgres" -}}
{{- if not (has .Values.deploymentMode $modes) -}}
{{- fail (printf "deploymentMode must be one of single-sqlite, single-postgres, or cluster-postgres; got %q" .Values.deploymentMode) -}}
{{- end -}}
{{- if and (gt (int .Values.replicaCount) 1) (not (include "phlox-gw.isCluster" .)) -}}
{{- fail "replicaCount greater than 1 requires deploymentMode: cluster-postgres" -}}
{{- end -}}
{{- if not .Values.existingSecret -}}
{{- if not .Values.secrets.sessionSecret -}}
{{- fail "set secrets.sessionSecret (openssl rand -base64 48) or existingSecret" -}}
{{- end -}}
{{- if and (include "phlox-gw.usesPostgres" .) (not .Values.secrets.databaseUrl) -}}
{{- fail "the postgres deployment modes require secrets.databaseUrl or existingSecret" -}}
{{- end -}}
{{- if not .Values.secrets.secretsKey -}}
{{- fail "set secrets.secretsKey (openssl rand -base64 32) or existingSecret; it encrypts provider credentials stored in the database" -}}
{{- end -}}
{{- end -}}
{{- end -}}
