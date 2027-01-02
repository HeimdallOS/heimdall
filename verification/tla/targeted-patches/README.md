<!--
SPDX-License-Identifier: Apache-2.0
Copyright The HeimdallOS Authors.
-->

# Selecting a document for JSON Patch

PR #231 scans the input documents with documentTarget.matches, rejects a missing or ambiguous target, then calls update. The three document positions include two kinds with the same name and two instances of one kind. An empty name matches all instances of the requested kind.

The patch replaces a list, possibly with an empty list, then tests a condition that can fail. The private working value represents intermediate JSON operations. Only the result returned by apply is visible to the caller. Isolated checks the values at all unrelated positions. Complete also detects a patcher that always rejects.

The identities stay fixed. The model omits YAML parsing, changes to identity fields, legacy aliases and the separate strategic merge implementation.
