# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
# prepared is the pinned upstream kernel-prepare target (tools, LLVM and source).
FROM prepared AS compiled
ARG SOURCE_DATE_EPOCH
ARG MODULE_CERT_SHA256
ENV KBUILD_BUILD_USER=heimdall KBUILD_BUILD_HOST=builder KBUILD_BUILD_VERSION=1
ENV LC_ALL=C TZ=UTC
COPY upstream/kernel/build/ /pkg/
COPY build.sh kernel.sh configure.sh /integration/
COPY patches/ /integration/patches/
COPY kernel.spdx.json /rootfs/usr/share/spdx/kernel.spdx.json
COPY upstream/LICENSE /rootfs/usr/share/licenses/kernel-recipe/LICENSE
RUN --mount=type=secret,id=kernel_key,required=true \
    export KBUILD_BUILD_TIMESTAMP="$(date -u -d @${SOURCE_DATE_EPOCH} '+%Y-%m-%d %H:%M:%S')" && \
    bash /integration/build.sh && bash /integration/kernel.sh && \
    mkdir -p /rootfs/usr/share/licenses/linux && \
    cp /src/COPYING /src/LICENSES/preferred/GPL-2.0 /rootfs/usr/share/licenses/linux/ && \
    cp /src/.config /rootfs/boot/config && \
    cp /src/Module.symvers /rootfs/boot/Module.symvers && \
    cp /src/include/config/kernel.release /rootfs/boot/kernel.release && \
    ! grep -RIlE -- '-----BEGIN ([A-Z]+ )?PRIVATE KEY-----' /rootfs /src/certs

FROM scratch AS kernel
ARG MODULE_CERT_SHA256
LABEL org.opencontainers.image.source="https://github.com/HeimdallOS/heimdall"
LABEL org.heimdallos.kernel.certificate-sha256="${MODULE_CERT_SHA256}"
COPY --from=compiled /rootfs/ /

FROM compiled AS boot-test-files
ARG TARGETARCH
RUN mkdir /boot-test && \
    case "$TARGETARCH" in \
      arm64) cp /src/arch/arm64/boot/Image /boot-test/qemu-kernel;; \
      amd64) cp /rootfs/boot/vmlinuz /boot-test/qemu-kernel;; \
      *) exit 2;; \
    esac
FROM scratch AS boot-test
COPY --from=boot-test-files /boot-test/ /
COPY --from=compiled /rootfs/usr/lib/modules/ /modules/
COPY --from=compiled /rootfs/boot/kernel.release /kernel.release
COPY --from=compiled /rootfs/certs/module-signing.pem /module-signing.pem

FROM compiled AS sdk
LABEL org.opencontainers.image.source="https://github.com/HeimdallOS/heimdall"
WORKDIR /src
