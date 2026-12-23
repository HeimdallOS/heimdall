# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
variable "node" {
  type    = string
  default = "172.28.70.2"
}

variable "installer" {
  type    = string
  default = "ghcr.io/heimdallos/installer:v1.15.0-heimdall.1"
}

resource "talos_machine_secrets" "cluster" {
  talos_version = "v1.14.8"
}

data "talos_machine_configuration" "controlplane" {
  cluster_name       = "compat"
  cluster_endpoint   = "https://${var.node}:6443"
  machine_type       = "controlplane"
  talos_version      = "v1.14.8"
  kubernetes_version = "1.36.0"
  machine_secrets    = talos_machine_secrets.cluster.machine_secrets
  config_patches = [
    yamlencode({
      apiVersion = "v1alpha1"
      kind       = "UnattendedInstallConfig"
      installer  = { image = var.installer }
      provisioning = {
        diskSelector = { match = "disk.dev_path == '/dev/vda'" }
      }
    }),
    yamlencode({
      apiVersion     = "v1alpha1"
      kind           = "KubeNetworkConfig"
      podSubnets     = ["172.30.0.0/16"]
      serviceSubnets = ["172.31.0.0/16"]
    })
  ]
}

resource "talos_machine_configuration_apply" "controlplane" {
  node                        = var.node
  endpoint                    = var.node
  client_configuration        = talos_machine_secrets.cluster.client_configuration
  machine_configuration_input = data.talos_machine_configuration.controlplane.machine_configuration
}

resource "talos_machine_bootstrap" "cluster" {
  depends_on           = [talos_machine_configuration_apply.controlplane]
  node                 = var.node
  endpoint             = var.node
  client_configuration = talos_machine_secrets.cluster.client_configuration
}

data "talos_cluster_health" "cluster" {
  depends_on           = [talos_machine_bootstrap.cluster]
  client_configuration = talos_machine_secrets.cluster.client_configuration
  control_plane_nodes  = [var.node]
  endpoints            = [var.node]
}
