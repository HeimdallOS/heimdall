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
          storageClassName: {{ $v.storageClass }}
          resources: { requests: { storage: {{ $v.diskSize }} } }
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
      # The Service sends clients to a machine only while its API server listens.
      readinessProbe:
        tcpSocket: { port: 6443 }
        periodSeconds: 5
        failureThreshold: 2
      {{- end }}
      domain:
        cpu:
          cores: {{ $v.cores }}
        memory:
          guest: {{ $v.memory }}
        firmware:
          bootloader: { efi: { secureBoot: false } }
        resources:
          requests:
            cpu: {{ mul 50 $v.cores }}m
            memory: {{ $v.memoryRequest | default $v.memory }}
          limits:
            cpu: {{ $v.cores | quote }}
            memory: {{ $v.memory }}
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
          emptyDisk: { capacity: {{ $v.diskSize }} }
          {{- end }}
        - name: media
          containerDisk: { image: {{ $v.image | quote }} }
        - name: config
          cloudInitNoCloud: { secretRef: { name: {{ .name }}-config } }
{{- end }}
