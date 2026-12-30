# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# The catalog of HeimdallOS for Cozystack. See README.md.
COZYPKG ?= cozypkg

# A copy with images that nobody pulls: the chart does not render without images.
release := $(shell sed -n 's/^appVersion: *//p' repos/heimdallos/packages/apps/heimdallos/Chart.yaml)
digest := sha256:$(shell printf '0%.0s' $$(seq 64))
staged = tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT; \
	NODE_IMAGE=example.test/node@$(digest) PROVISIONER_IMAGE=example.test/provisioner@$(digest) \
	INSTALLER_IMAGE=ghcr.io/heimdallos/installer:v$(release)@$(digest) tools/stage.sh "$$tmp" >/dev/null

SHELL := bash
.SHELLFLAGS := -euo pipefail -c

.PHONY: check validate gen

check:            ## the catalog's own checks, mistakes included
	python3 tools/check.py
	$(staged); python3 tools/check-injection.py "$$tmp"/heimdallos/packages/apps/* "$$tmp"/heimdallos/packages/system/*

validate:         ## Cozystack's validator
	$(staged); $(COZYPKG) validate "$$tmp/heimdallos"

gen:              ## the catalog entry, from the chart and appdefs.yaml
	python3 tools/gen-appdefs.py repos/heimdallos/packages/system/heimdallos-rd
