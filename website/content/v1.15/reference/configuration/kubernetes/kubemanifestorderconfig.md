---
description: |
    KubeManifestOrderConfig is a manifest order config document.
    KubeManifestOrderConfig applies manifests in the order of a list.

    The default manifests and the ones that are not in the list are applied first.
    The listed ones follow one after another, and the objects of a manifest in the order of the file.
    After each new CustomResourceDefinition the node waits up to one minute until the API server has established it.
    At the first manifest that cannot be downloaded or applied the node stops, and it tries again until it succeeds.

    Without this document the node creates all namespaces first, then all CustomResourceDefinitions, and does not wait.

    Use the same document on all control plane nodes.
    `talosctl upgrade-k8s` does not follow the order yet.
title: KubeManifestOrderConfig
---

<!-- markdownlint-disable -->









{{< highlight yaml >}}
apiVersion: v1alpha1
kind: KubeManifestOrderConfig
# The names of the manifests, in the order in which they are applied.
manifests:
    - cilium-crds
    - cilium
    - network-policies
{{< /highlight >}}


| Field | Type | Description | Value(s) |
|-------|------|-------------|----------|
|`manifests` |[]string |The names of the manifests, in the order in which they are applied.<br><br>A name belongs to a KubeExternalManifestConfig, a KubeInlineManifestConfig or an entry of `cluster.inlineManifests`.<br>The URLs in `cluster.extraManifests` have no name. Use a KubeExternalManifestConfig for a URL in this list.<br><br>A patch replaces the whole list.  | |






