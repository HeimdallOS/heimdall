# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
source ~/rel/lib.sh
mkdir -p ~/tut && cd ~/tut
V=v1.15.0-heimdall.1
run curl -fsSLo talosctl https://github.com/siderolabs/talos/releases/download/v1.15.0-rc.0/talosctl-linux-amd64
run sudo install -m 0755 talosctl /usr/local/bin/talosctl
run curl -fsSLo kubectl https://dl.k8s.io/release/v1.38.0-rc.0/bin/linux/amd64/kubectl
run sudo install -m 0755 kubectl /usr/local/bin/kubectl
run mkdir heimdallos
run cd heimdallos
run "for f in vmlinuz-amd64 initramfs-amd64.xz sha256sum.txt images.txt; do curl -fsSLO https://github.com/HeimdallOS/heimdall/releases/download/$V/\$f; done"
run sha256sum --check --ignore-missing sha256sum.txt
run cat images.txt
run "cat > no-hosted-discovery.yaml <<'EOF'
apiVersion: v1alpha1
kind: DiscoveryServiceConfig
name: default
\$patch: delete
EOF"
