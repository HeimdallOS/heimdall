{{- /*
SPDX-License-Identifier: Apache-2.0
Copyright The HeimdallOS Authors.

A virtual machine that installs HeimdallOS on its own disk. Its disks, in the
order the firmware tries them:

  system  empty at first; the installation makes it bootable. It is the first
          virtio disk, /dev/vda, which the machine configuration names
  media   the installation media, a containerDisk
  config  the Secret <name>-config as a NoCloud disk. heimdall-provisioner
          writes it, and the machine does not start before it exists

Arguments: root, name, controlPlane.
*/ -}}
{{- define "heimdallos.machine" -}}
{{- $v := .root.Values }}
{{- $volume := and .controlPlane $v.storageClass }}
{{- /* The disk is a file of the pod. A gibibyte more is for its format and the logs of the pod, so a full disk is not a reason to evict the machine. */}}
{{- $scratch := printf "%dGi" (add 1 (trimSuffix "Gi" $v.diskSize | int)) }}
{{- $role := ternary "control-plane" "worker" .controlPlane }}
apiVersion: kubevirt.io/v1
kind: VirtualMachine
metadata:
  name: {{ .name }}
  labels: {{- include "heimdallos.labels" .root | nindent 4 }}
spec:
  runStrategy: Always
  {{- if $volume }}
  dataVolumeTemplates:
    - metadata:
        name: {{ .name }}
      spec:
        source: { blank: {} }
        storage:
          storageClassName: {{ $v.storageClass | quote }}
          resources: { requests: { storage: {{ $v.diskSize | quote }} } }
  {{- end }}
  template:
    metadata:
      labels:
        {{- include "heimdallos.selector" .root | nindent 8 }}
        catalog.heimdallos.dev/role: {{ $role }}
        catalog.heimdallos.dev/machine: {{ .name }}
    spec:
      architecture: amd64
      evictionStrategy: None
      terminationGracePeriodSeconds: 60
      affinity:
        podAntiAffinity:
          preferredDuringSchedulingIgnoredDuringExecution:
            - weight: 100
              podAffinityTerm:
                topologyKey: kubernetes.io/hostname
                labelSelector:
                  matchLabels:
                    {{- include "heimdallos.selector" .root | nindent 20 }}
                    catalog.heimdallos.dev/role: {{ $role }}
      {{- if .controlPlane }}
      # Ready means that the API server reads from etcd. That of a machine which
      # is only a learner in etcd can't, so a learner gets no clients and does
      # not count for the PodDisruptionBudget.
      readinessProbe:
        httpGet: { scheme: HTTPS, port: 6443, path: /readyz }
        periodSeconds: 5
        timeoutSeconds: 5
        failureThreshold: 2
      {{- end }}
      domain:
        cpu:
          cores: {{ int $v.cores }}
        memory:
          guest: {{ $v.memory | quote }}
        firmware:
          bootloader: { efi: { secureBoot: false } }
        resources:
          requests:
            cpu: {{ printf "%dm" (mul 50 $v.cores) | quote }}
            memory: {{ $v.memoryRequest | default $v.memory | quote }}
            {{- if not $volume }}
            ephemeral-storage: {{ $scratch | quote }}
            {{- end }}
          limits:
            cpu: {{ $v.cores | quote }}
            memory: {{ $v.memory | quote }}
            {{- if not $volume }}
            ephemeral-storage: {{ $scratch | quote }}
            {{- end }}
        devices:
          rng: {}
          disks:
            - { name: system, bootOrder: 1, disk: { bus: virtio } }
            - { name: media, bootOrder: 2, cdrom: { bus: sata } }
            - { name: config, disk: { bus: virtio } }
          # The machine has to have the address of its pod: etcd and the kubelets
          # tell each other the address they see on their own interface.
          interfaces:
            - { name: default, bridge: {} }
      networks:
        - { name: default, pod: {} }
      volumes:
        - name: system
          {{- if $volume }}
          dataVolume: { name: {{ .name }} }
          {{- else }}
          emptyDisk: { capacity: {{ $v.diskSize | quote }} }
          {{- end }}
        - name: media
          containerDisk: { image: {{ include "heimdallos.image" (dict "root" .root "name" "node") | quote }} }
        - name: config
          cloudInitNoCloud: { secretRef: { name: {{ .name }}-config } }
{{- end }}
