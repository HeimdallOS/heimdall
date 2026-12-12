# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
# Verifies the signatures, the checksums and the SBOM attestation of the release.
source ~/rel/lib.sh
mkdir -p ~/verify && cd ~/verify
V=v1.15.0-heimdall.1
ID="--certificate-identity-regexp '^https://github.com/HeimdallOS/heimdall/\.github/workflows/heimdall-release\.yaml@' --certificate-oidc-issuer https://token.actions.githubusercontent.com"
run cosign version '|' grep GitVersion
run "for f in sha256sum.txt sha256sum.txt.bundle vmlinuz-amd64 initramfs-amd64.xz metal-amd64.iso heimdall-amd64.spdx.json; do curl -fsSLO https://github.com/HeimdallOS/heimdall/releases/download/$V/\$f; done"
run cosign verify-blob sha256sum.txt --bundle sha256sum.txt.bundle $ID
run sha256sum --check --ignore-missing sha256sum.txt
run "cosign verify ghcr.io/heimdallos/installer:$V $ID | jq -r '.[0].optional | {Issuer, Subject, githubWorkflowRef, githubWorkflowSha}'"
run "cosign verify ghcr.io/heimdallos/imager:$V $ID > /dev/null && echo imager: signature verified"
run "cosign verify-attestation --type spdxjson ghcr.io/heimdallos/installer:$V $ID > attestation.json && echo SBOM attestation verified"
run "jq -r '.payload' attestation.json | base64 -d | jq -r '.predicateType, .predicate.name, (.predicate.packages | length | tostring) + \" packages\"'"
run "jq -r '.payload' attestation.json | base64 -d | jq -r '.predicate.packages[] | select(.name == \"linux\" or .name == \"containerd\" or .name == \"etcd\" or .name == \"runc\") | .name + \" \" + .versionInfo' | sort -u"
run "jq -r '.name, (.packages | length | tostring) + \" packages\"' heimdall-amd64.spdx.json"
run "curl -fsSL https://github.com/HeimdallOS/heimdall/releases/download/$V/images.txt"
run "crane digest ghcr.io/heimdallos/installer:$V"
