# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
FROM sdk AS module
ARG TARGETARCH
COPY v4l2loopback/ /module/
WORKDIR /module
RUN case "$TARGETARCH" in arm64) arch=arm64;; amd64) arch=x86;; *) exit 2;; esac && \
    make -C /src M=/module ARCH="$arch" LLVM=1 -j2 modules && \
    llvm-strip --strip-debug v4l2loopback.ko
# Sign in a clean SDK stage; never execute tools from the extension build.
FROM sdk AS signed
ARG MODULE_CERT_SHA256
WORKDIR /module
COPY --from=module /module/v4l2loopback.ko /module/COPYING /module/
COPY verify-module.py /integration/verify-module.py
RUN test -f v4l2loopback.ko && test ! -L v4l2loopback.ko && \
    test -f COPYING && test ! -L COPYING && \
    llvm-readelf --file-header v4l2loopback.ko > /dev/null
RUN --network=none --mount=type=secret,id=kernel_key,required=true \
    openssl x509 -in /run/secrets/kernel_key -outform DER -out /tmp/module-cert.der && \
    test "$(sha256sum /tmp/module-cert.der | cut -d ' ' -f 1)" = "$MODULE_CERT_SHA256" && \
    cmp /tmp/module-cert.der /rootfs/certs/module-signing.der && \
    /src/scripts/sign-file sha512 /run/secrets/kernel_key /rootfs/certs/module-signing.pem v4l2loopback.ko && \
    python3 /integration/verify-module.py v4l2loopback.ko /rootfs/certs/module-signing.pem && \
    release=$(cat /src/include/config/kernel.release) && \
    install -D -m 644 v4l2loopback.ko "/extension/rootfs/usr/lib/modules/$release/extra/v4l2loopback.ko" && \
    install -D -m 644 COPYING /extension/rootfs/usr/local/share/licenses/v4l2loopback/COPYING && \
    cp /rootfs/certs/module-signing.pem /extension/module-signing.pem && \
    printf '%s\n' "$release" > /extension/kernel.release && \
    rm /tmp/module-cert.der
COPY manifest.yaml /extension/manifest.yaml
FROM scratch
ARG MODULE_CERT_SHA256
LABEL org.opencontainers.image.source="https://github.com/HeimdallOS/heimdall"
LABEL org.heimdallos.kernel.certificate-sha256="${MODULE_CERT_SHA256}"
COPY --from=signed /extension/ /
