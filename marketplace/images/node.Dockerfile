# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# The installation media as a disk that KubeVirt boots a machine from. The
# context holds heimdallos.iso, made by tools/media.sh.
FROM scratch
COPY --chown=107:107 heimdallos.iso /disk/heimdallos.iso
