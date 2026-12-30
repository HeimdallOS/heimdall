<!--
SPDX-License-Identifier: Apache-2.0
Copyright The HeimdallOS Authors.
-->

# Replacing a cluster member

The two IDs stand for distinct addresses under the same node name. The model enumerates both ID orders, both list orders and local ownership. ReadOne follows preferAffiliate in PR #234. Publish represents the final Member visible after reconciliation. It omits transient writes in the old controller.

A surviving peer has already seen the old identity. A restarted peer may see the stale entry last. In that case even a deterministic selection rule can publish the wrong address. A tie uses the smaller ID. Once the stale identity expires, another reconciliation must select the replacement. The model assumes eventual expiry, a stable replacement and progress by the controller. It does not infer a TTL from cluster logs.
