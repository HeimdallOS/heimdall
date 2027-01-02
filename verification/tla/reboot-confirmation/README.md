<!--
SPDX-License-Identifier: Apache-2.0
Copyright The HeimdallOS Authors.
-->

# Interactive reboot confirmation

PR #236 tracks two pending nodes. Each starts on its original boot. The second interrupt captures the active names. The client asks for confirmation, checks each target against the active set and reads the boot ID. A script exits on its first interrupt. A completed node can disappear from the tracker independently of boot events.

Consent and Verified concern what the client observed. SameBoot concerns the instant the server accepts the force request. These are separate events. The client can finish reading the original boot ID before a reboot and deliver the RPC afterwards. The counterexample assumes that delivery on the new boot is possible. It does not show that a particular gRPC connection retries across a reboot.

The serverFence configuration is a proposed contract. It requires the server to compare the expected boot ID atomically with acceptance. The current Reboot API has no such precondition. The model omits transport failures, actual RPC execution, timeouts and the terminal driver.
