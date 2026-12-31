---
description: |
    KubeMachineCAConfig is a machine CA config document.
    KubeMachineCAConfig publishes the certificates of the machine CA to Kubernetes.

    Clients in the cluster use them to verify the certificates of the nodes.
    Only certificates are published, never keys.

    Without this document the node does not publish them.
title: KubeMachineCAConfig
---

<!-- markdownlint-disable -->









{{< highlight yaml >}}
apiVersion: v1alpha1
kind: KubeMachineCAConfig
# Publish the certificates in ConfigMaps.
configMap:
    # The list of Kubernetes namespaces which get a ConfigMap named `machine-ca.crt`.
    namespaces:
        - monitoring
{{< /highlight >}}


| Field | Type | Description | Value(s) |
|-------|------|-------------|----------|
|`configMap` |<a href="#KubeMachineCAConfig.configMap">MachineCAConfigMap</a> |Publish the certificates in ConfigMaps.  | |




## configMap {#KubeMachineCAConfig.configMap}

MachineCAConfigMap describes the ConfigMaps with the certificates of the machine CA.




| Field | Type | Description | Value(s) |
|-------|------|-------------|----------|
|`namespaces` |[]string |The list of Kubernetes namespaces which get a ConfigMap named `machine-ca.crt`.<br><br>The key `ca.crt` holds the certificates of all machine CAs the control plane nodes accept.<br>While the machine CA is rotated, these are both the old and the new one.<br><br>A namespace does not have to exist yet: the ConfigMap is created once it does.<br>The ConfigMap is deleted when the namespace is removed from the list.<br>The name is reserved in these namespaces: another ConfigMap with this name is overwritten.<br><br>Use the same list on all control plane nodes.  | |








