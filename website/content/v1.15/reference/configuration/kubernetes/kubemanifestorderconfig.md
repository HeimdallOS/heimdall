---
description: |
    KubeManifestOrderConfig is a manifest order config document.
    KubeManifestOrderConfig makes the control plane apply the listed bootstrap manifests one after another.

    Without this document, the control plane applies all objects of all bootstrap manifests in one pass:
    first the namespaces, then the CustomResourceDefinitions (CRDs), then everything else.
    An object whose kind a CRD in the same pass defines can fail, because the API server may not serve the new kind yet.

    With this document, the control plane first applies the default manifests and all manifests that are not listed, as it does without the document.
    Then it applies the listed manifests in the order of the list, and the objects of each manifest in the order of the file.
    After it creates a CRD, it waits up to one minute until the API server reports the CRD as established, and only then applies the next object.
    It stops at the first listed manifest that it cannot download or apply, and tries again later.
    Within one manifest, a namespace or a CRD has to come before the objects that use it.

    `talosctl upgrade-k8s` does not follow the order yet: it applies all manifests in one pass.

    A node without support for this document, such as Talos Linux or an older HeimdallOS release, refuses the machine configuration with it.
    Remove the document before you roll a node back to such a release.
title: KubeManifestOrderConfig
---

<!-- markdownlint-disable -->









{{< highlight yaml >}}
apiVersion: v1alpha1
kind: KubeManifestOrderConfig
# The names of the manifests to apply in order.
manifests:
    - cilium-crds
    - cilium
    - network-policies
{{< /highlight >}}


| Field | Type | Description | Value(s) |
|-------|------|-------------|----------|
|`manifests` |[]string |The names of the manifests to apply in order.<br><br>A name is the `name` of a `KubeInlineManifestConfig` or a `KubeExternalManifestConfig` document,<br>or the `name` of an entry of `.cluster.inlineManifests`.<br>The URLs in `.cluster.extraManifests` and in `.cluster.network.cni.urls` have no name and cannot be listed.<br>Each name has to belong to exactly one manifest and can be listed once.<br><br>A patch replaces the whole list.  | |






