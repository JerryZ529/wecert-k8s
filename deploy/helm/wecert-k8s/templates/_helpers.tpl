{{/* The name of the chart. */}}
{{- define "wecert-k8s.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* A fully qualified app name. */}}
{{- define "wecert-k8s.fullname" -}}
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

{{/* Labels applied to every resource of the chart. */}}
{{- define "wecert-k8s.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/name: {{ include "wecert-k8s.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end -}}

{{/* Selector labels. */}}
{{- define "wecert-k8s.selectorLabels" -}}
app.kubernetes.io/name: {{ include "wecert-k8s.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* The controller image. */}}
{{- define "wecert-k8s.image" -}}
{{- .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion -}}
{{- end -}}

{{/* The service account the controller runs as. */}}
{{- define "wecert-k8s.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "wecert-k8s.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- default "default" .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{/* Checks the values that would otherwise fail in a confusing way. */}}
{{- define "wecert-k8s.validate" -}}
{{- if and .Values.console.enabled (lt (len .Values.console.token) 16) -}}
{{- fail "console.token must have at least 16 characters when console.enabled is true. Generate one with: openssl rand -hex 32" -}}
{{- end -}}
{{- end -}}
