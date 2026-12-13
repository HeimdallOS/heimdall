# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.

.PHONY: talosctl-alias
talosctl-alias: ## Builds the candidate compatibility alias as _out/alias/talosctl.
	mkdir -p $(ARTIFACTS)/alias
	CGO_ENABLED=0 go build -o $(ARTIFACTS)/alias/talosctl ./cmd/heimdall-talosctl
