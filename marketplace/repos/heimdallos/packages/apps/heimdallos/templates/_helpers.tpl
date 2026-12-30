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

{{- /*
The images: node, provisioner and installer. They are not values, because who
orders a cluster must not choose what the provisioner's rights run with.
tools/stage.sh writes the file, with digests, when the chart is published.
*/ -}}
{{- define "heimdallos.image" -}}
{{- $images := .root.Files.Get "images.yaml" | fromYaml }}
{{- get $images .name | required (printf "this copy of the chart has no image for the %s: install the published chart, or make a copy with marketplace/tools/stage.sh" .name) }}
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
{{- if and $v.memoryRequest (gt (include "heimdallos.mebibytes" $v.memoryRequest | int) (include "heimdallos.mebibytes" $v.memory | int)) }}
{{- fail (printf "memoryRequest is %s, more than memory, %s" $v.memoryRequest $v.memory) }}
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
{{- if .Release.IsUpgrade }}{{ include "heimdallos.checkUpgrade" . }}{{ end }}
{{- end }}

{{- /*
What an upgrade must not do to a cluster that has data. The machines that run
are asked, so this works only where helm talks to a cluster.
*/ -}}
{{- define "heimdallos.checkUpgrade" -}}
{{- $v := .Values }}
{{- range $i := until 3 }}
{{- $name := printf "%s-%d" $.Release.Name $i }}
{{- $there := lookup "kubevirt.io/v1" "VirtualMachine" $.Release.Namespace $name }}
{{- if and $there (ge $i (int $v.controlPlanes)) }}
{{- fail (printf "controlPlanes can't be lowered to %d while the machine %s exists: etcd would still count it as a member and could lose its quorum" (int $v.controlPlanes) $name) }}
{{- end }}
{{- if $there }}
{{- $class := "" }}
{{- range $there.spec.dataVolumeTemplates }}{{ $class = .spec.storage.storageClassName }}{{ end }}
{{- if ne $class ($v.storageClass | default "") }}
{{- fail (printf "storageClass can't change from %q to %q: the machine %s would start with another disk, and the data of the cluster would stay on the old one" $class ($v.storageClass | default "") $name) }}
{{- end }}
{{- end }}
{{- end }}
{{- end }}
