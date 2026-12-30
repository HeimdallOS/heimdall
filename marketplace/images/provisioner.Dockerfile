# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# The context holds a static heimdall-provisioner for each architecture.
FROM scratch
ARG TARGETARCH
COPY --chmod=0755 heimdall-provisioner-${TARGETARCH} /heimdall-provisioner
USER 65532:65532
ENTRYPOINT ["/heimdall-provisioner"]
