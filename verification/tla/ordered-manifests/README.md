<!--
SPDX-License-Identifier: Apache-2.0
Copyright The HeimdallOS Authors.
-->

# Ordered manifests

The opt-in path in PR #235 applies a CRD, waits for Established and resets the discovery mapper before it processes a dependent object. The model tracks two pairs in configuration order. One tick represents a poll, with three ticks standing in for the one-minute timeout. A server may never establish a definition.

Stop can interrupt a wait after applyObjects recorded the CRD. The next attempt starts at the first pair and retains the partial inventory, as applyManifests does on error. The model allows one retry. A failed second attempt is a reported stop. Settled requires a result even if the server never responds successfully.

Waited and Refreshed check entry to the dependent lookup. Resetting a mapper does not guarantee that the server already advertises the resource. The model excludes concurrent deletion, admission failures and the actual content of API responses.
