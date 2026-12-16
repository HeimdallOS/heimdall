<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Kernel patch series

Apply these patches in `series` order after the pinned package recipe's patches,
with zero fuzz. Imported Linux patches retain their upstream authorship,
sign-offs and GPL-2.0-only terms; this README does not relicense them.

`0001-objtool-signal-stack.patch` is the unmodified patch for upstream commit
[244c6190fc44547c5bd8e5a9d927aa354bbf8737](https://git.kernel.org/tip/244c6190fc44547c5bd8e5a9d927aa354bbf8737),
“objtool: Fix signal handler stack size calculation”. The native amd64 candidate
failed in `init_signal_handler` with `sigaltstack failed: Out of memory` when the
musl build tool used a fixed signal-stack size smaller than the host required.
The fix adds the kernel's `AT_MINSIGSTKSZ` to the handler's stack allocation.
It changes a build-time tool, not the target kernel's runtime interfaces.

Remove the backport when the pinned kernel already contains this upstream fix.
The original arm64 candidate predates this patch and did not build x86 objtool.
