{{- /*
SPDX-License-Identifier: Apache-2.0
Copyright The HeimdallOS Authors.
*/ -}}

{{- define "heimdallos.selector" -}}
app.kubernetes.io/name: heimdallos
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "heimdallos.labels" -}}
{{ include "heimdallos.selector" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "heimdallos.installerImage" -}}
{{ .Values.installerImage | default (printf "ghcr.io/heimdallos/installer:v%s" .Chart.AppVersion) }}
{{- end }}

{{- /* The names of all machines, as a JSON list. The provisioner makes the same names. */ -}}
{{- define "heimdallos.machines" -}}
{{- $names := list }}
{{- range $i := until (int .Values.controlPlanes) }}{{ $names = append $names (printf "%s-%d" $.Release.Name $i) }}{{ end }}
{{- range $i := until (int .Values.workers) }}{{ $names = append $names (printf "%s-worker-%d" $.Release.Name $i) }}{{ end }}
{{- toJson $names }}
{{- end }}

{{- /* Mebibytes in a quantity such as 2Gi or 1536Mi; the schema allows only these two units. */ -}}
{{- define "heimdallos.mebibytes" -}}
{{- if hasSuffix "Gi" . -}}{{ mul 1024 (trimSuffix "Gi" . | int) }}{{- else -}}{{ trimSuffix "Mi" . | int }}{{- end -}}
{{- end }}

{{- /* What can't work is refused here, before a virtual machine starts. */ -}}
{{- define "heimdallos.check" -}}
{{- $v := .Values }}
{{- if lt (include "heimdallos.mebibytes" $v.memory | int) 3072 }}
{{- fail (printf "memory is %s, and a machine needs at least 3Gi" $v.memory) }}
{{- end }}
{{- if and $v.memoryRequest (gt (include "heimdallos.mebibytes" $v.memoryRequest | int) (include "heimdallos.mebibytes" $v.memory | int)) }}
{{- fail (printf "memoryRequest is %s, more than memory, %s" $v.memoryRequest $v.memory) }}
{{- end }}
{{- if lt (trimSuffix "Gi" $v.diskSize | int) 10 }}
{{- fail (printf "diskSize is %s, and a machine needs at least 10Gi" $v.diskSize) }}
{{- end }}
{{- if and $v.storageClass (gt (int $v.controlPlanes) 1) }}
{{- fail "storageClass works with one control plane machine: machines that all restart get new addresses, and etcd members that know each other only by the old ones can't find a quorum" }}
{{- end }}
{{- if eq $v.podSubnet $v.serviceSubnet }}
{{- fail (printf "podSubnet and serviceSubnet are both %s, and must not overlap" $v.podSubnet) }}
{{- end }}
{{- if gt (len .Release.Name) 50 }}
{{- fail (printf "the name %s is too long: machine names are made from it, and 50 characters is the most that fits" .Release.Name) }}
{{- end }}
{{- end }}
