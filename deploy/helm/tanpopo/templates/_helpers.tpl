{{- define "tanpopo.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "tanpopo.fullname" -}}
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

{{- define "tanpopo.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "tanpopo.labels" -}}
helm.sh/chart: {{ include "tanpopo.chart" . }}
app.kubernetes.io/name: {{ include "tanpopo.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "tanpopo.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "tanpopo.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- default "default" .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{- define "tanpopo.image" -}}
{{- $repo := .Values.image.repository -}}
{{- $registry := .Values.image.registry | default "" -}}
{{- if $registry -}}
{{- $parts := splitList "/" $repo -}}
{{- $path := $repo -}}
{{- if gt (len $parts) 1 -}}
{{- $path = join "/" (slice $parts 1) -}}
{{- end -}}
{{- printf "%s/%s:%s" (trimSuffix "/" $registry) $path .Values.image.tag -}}
{{- else -}}
{{- printf "%s:%s" $repo .Values.image.tag -}}
{{- end -}}
{{- end -}}

{{- define "tanpopo.podSecurityContext" -}}
{{- $psc := dict "runAsNonRoot" true "seccompProfile" (dict "type" "RuntimeDefault") -}}
{{- if not .Values.openshift.arbitraryUid -}}
{{- $_ := set $psc "runAsUser" .Values.podSecurityContext.runAsUser -}}
{{- $_ := set $psc "runAsGroup" .Values.podSecurityContext.runAsGroup -}}
{{- $_ := set $psc "fsGroup" .Values.podSecurityContext.fsGroup -}}
{{- end -}}
{{- toYaml $psc -}}
{{- end -}}
