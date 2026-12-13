# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.

.PHONY: talosctl-alias
talosctl-alias: ## Builds the candidate compatibility alias as _out/alias/talosctl.
	mkdir -p $(ARTIFACTS)/alias
	CGO_ENABLED=0 go build -o $(ARTIFACTS)/alias/talosctl ./cmd/heimdall-talosctl

.PHONY: heimdall-qemu talosctl-alias-linux-amd64 heimdall-qemu-linux-amd64
heimdall-qemu: ## Builds the MPL QEMU developer tool using the existing provisioner.
	mkdir -p $(ARTIFACTS)/alias
	CGO_ENABLED=0 go build -o $(ARTIFACTS)/alias/heimdall-qemu ./cmd/heimdall-qemu

talosctl-alias-linux-amd64:
	@$(MAKE) local-talosctl-alias-linux-amd64 DEST=$(ARTIFACTS) PUSH=false

heimdall-qemu-linux-amd64:
	@$(MAKE) local-heimdall-qemu-linux-amd64 DEST=$(ARTIFACTS) PUSH=false
