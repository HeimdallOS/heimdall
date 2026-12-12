# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Verifies the signatures, the checksums and the SBOM attestation of the release.
source ~/rel/lib.sh
rm -rf ~/verify && mkdir -p ~/verify && cd ~/verify
V=v1.15.0-heimdall.1
ID="--certificate-identity https://github.com/HeimdallOS/heimdall/.github/workflows/heimdall-release.yaml@refs/tags/$V --certificate-oidc-issuer https://token.actions.githubusercontent.com"
run cosign version '|' grep GitVersion
run "for f in sha256sum.txt sha256sum.txt.bundle vmlinuz-amd64 initramfs-amd64.xz metal-amd64.iso heimdall-amd64.spdx.json; do curl -fsSLO https://github.com/HeimdallOS/heimdall/releases/download/$V/\$f; done"
run cosign verify-blob sha256sum.txt --bundle sha256sum.txt.bundle $ID
run sha256sum --check --ignore-missing sha256sum.txt
run "jq -r .verificationMaterial.certificate.rawBytes sha256sum.txt.bundle | base64 -d | openssl x509 -inform DER -noout -ext subjectAltName"
run cosign verify ghcr.io/heimdallos/installer:$V $ID
run "cosign verify ghcr.io/heimdallos/imager:$V $ID > /dev/null && echo imager: signature verified"
run "cosign verify ghcr.io/heimdallos/installer-base:$V $ID > /dev/null && echo installer-base: signature verified"
run "cosign verify-attestation --type spdxjson ghcr.io/heimdallos/installer:$V $ID > attestation.json && echo SBOM attestation verified"
run "jq -r .payload attestation.json | base64 -d | jq -r '.predicateType, .predicate.name, (.predicate.packages | length | tostring) + \" packages\"'"
run "jq -r '.packages[] | select(.name == (\"kernel\", \"containerd\", \"runc\", \"musl\", \"openssl\", \"systemd-udevd\")) | .name + \" \" + .versionInfo' heimdall-amd64.spdx.json"
run "curl -fsSL https://github.com/HeimdallOS/heimdall/releases/download/$V/images.txt"
run crane digest ghcr.io/heimdallos/installer:$V
