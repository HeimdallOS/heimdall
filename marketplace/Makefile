# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# The catalog of HeimdallOS for Cozystack. See README.md.
COZYPKG ?= cozypkg

.PHONY: check validate gen

check:            ## the catalog's own checks, mistakes included
	python3 tools/check.py

validate:         ## Cozystack's validator
	$(COZYPKG) validate repos/heimdallos

gen:              ## the catalog entry, from the chart and appdefs.yaml
	python3 tools/gen-appdefs.py repos/heimdallos/packages/system/heimdallos-rd
