<!--
SPDX-License-Identifier: Apache-2.0
Copyright The HeimdallOS Authors.
-->

# Resolving kubelet images

The model covers the planning and prefetch boundaries in PR #233. Node one is a control plane and node two is a worker. Each has an independent kubelet repository. Zero means no configured reference. A nonzero override supplies the explicit command flag for both nodes.

PlanNode represents planImages and componentImage.target. ReadError can stop planning before either node. The pull phase permits either order, followed by updates in node order. The properties check only image pulls and changes, since a dry run still reads machine configurations.

Repository IDs abstract away tags, suffixes and digests. The Go tests cover reference parsing. This model assumes pulls succeed and omits the other components, health checks and concurrent edits of machine configuration.
