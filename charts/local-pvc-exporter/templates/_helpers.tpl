{{- define "local-pvc-exporter.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "local-pvc-exporter.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "local-pvc-exporter.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "local-pvc-exporter.labels" -}}
helm.sh/chart: {{ include "local-pvc-exporter.chart" . }}
{{ include "local-pvc-exporter.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "local-pvc-exporter.selectorLabels" -}}
app.kubernetes.io/name: {{ include "local-pvc-exporter.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "local-pvc-exporter.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "local-pvc-exporter.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "local-pvc-exporter.httpPort" -}}
{{- $port := regexFind "[0-9]+$" .Values.listenAddress | atoi -}}
{{- if or (lt $port 1) (gt $port 65535) -}}
{{- fail "listenAddress must specify a numeric port between 1 and 65535" -}}
{{- end -}}
{{- $port -}}
{{- end -}}

{{- define "local-pvc-exporter.validateExtraArgs" -}}
{{- $settings := dict "listen-address" "listenAddress" "host-root" "hostRoot" "host-root-mount-path" "hostRootMountPath" -}}
{{- range .Values.extraArgs -}}
  {{- $flag := regexReplaceAll "^-{1,2}" (first (splitList "=" .)) "" -}}
  {{- if and (hasPrefix "-" .) (hasKey $settings $flag) -}}
    {{- fail (printf "extraArgs cannot override --%s. Set %s instead." $flag (get $settings $flag)) -}}
  {{- end -}}
{{- end -}}
{{- end -}}

{{/* Upgrades reusing old values may lack probe settings. Preserve explicit zero delays. */}}
{{- define "local-pvc-exporter.probeTimings" -}}
{{- range $key, $fallback := .defaults }}
{{ $key }}: {{ if hasKey $.values $key }}{{ get $.values $key }}{{ else }}{{ $fallback }}{{ end }}
{{- end -}}
{{- end -}}

{{- define "local-pvc-exporter.monitoringLabels" -}}
{{- $standard := include "local-pvc-exporter.labels" .root | fromYaml -}}
{{- toYaml (merge $standard (.labels | default dict)) -}}
{{- end -}}
