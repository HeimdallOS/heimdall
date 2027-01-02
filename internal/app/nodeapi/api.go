// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package nodeapi serves the node.heimdallos.dev API group, which lets
// kubectl and every other Kubernetes client read and manage HeimdallOS nodes.
//
// Every node runs the server. It answers two kinds of clients on one port:
//
//   - kube-apiserver, which reaches the server on a control plane node through
//     the Kubernetes API Aggregation Layer. These connections ask for the
//     server name nodeapi.kube-system.svc, are served with a certificate of the
//     cluster CA, and are authenticated and authorized by kube-apiserver:
//     front-proxy headers or TokenReview, then SubjectAccessReview. The control
//     plane answers for the whole cluster: it forwards a request to the node
//     the object belongs to, and a list fans out to every node.
//   - other nodes and node API clients, which connect with a client
//     certificate of the machine CA, the same certificates apid accepts. These
//     connections only ever see the node they are connected to.
//
// State is read from COSI resources and never written. Actions, such as
// reboots and resets, are resources that are created; the server enforces the
// safety rules of resets whatever client sends them.
package nodeapi

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// Group is the API group served by nodeapi.
	Group = "node.heimdallos.dev"
	// Version is the only version of the API group.
	Version = "v1alpha1"
	// GroupVersion is the apiVersion of every object.
	GroupVersion = Group + "/" + Version

	// Port is the TCP port nodeapi listens on, on every node.
	Port = 50003

	// ServiceName is the name of the Service in kube-system the APIService points to.
	ServiceName = "nodeapi"
	// ServiceNamespace is the namespace of the Service.
	ServiceNamespace = "kube-system"
	// AggregatedServerName is the TLS server name kube-apiserver asks for.
	AggregatedServerName = ServiceName + "." + ServiceNamespace + ".svc"

	// NodeLabel is the label which carries the name of the node an object belongs to.
	NodeLabel = Group + "/name"

	// FrontProxyClientName is the common name of the client certificate kube-apiserver uses for aggregated APIs.
	FrontProxyClientName = "front-proxy-client"
)

// fieldMetadata is the metadata field of an object.
const fieldMetadata = "metadata"

// Headers used between kube-apiserver and nodeapi, and between nodes.
const (
	headerRemoteUser   = "X-Remote-User"
	headerRemoteGroup  = "X-Remote-Group"
	headerRemoteExtra  = "X-Remote-Extra-"
	headerRemoteUID    = "X-Remote-Uid"
	headerForwardRole  = "X-Heimdall-Node-Role"
	headerForwardedFor = "X-Heimdall-Forwarded-By"
)

// NodeInfo summarizes one node: its version, machine type and health.
type NodeInfo struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Status NodeInfoStatus `json:"status"`
}

// NodeInfoStatus is what a node reports about itself.
type NodeInfoStatus struct {
	Hostname    string `json:"hostname"`
	Version     string `json:"version"`
	Arch        string `json:"arch"`
	MachineType string `json:"machineType"`
	// Stage is the machine stage: booting, running, rebooting, resetting and so on.
	Stage string `json:"stage"`
	// Ready is true when every condition the stage waits for is met.
	Ready bool `json:"ready"`
	// UnmetConditions lists what the node still waits for.
	UnmetConditions []UnmetCondition `json:"unmetConditions,omitempty"`
}

// UnmetCondition is one condition the node waits for.
type UnmetCondition struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// NodeService is a system service of a node.
type NodeService struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Status NodeServiceStatus `json:"status"`
}

// NodeServiceStatus is the state of a system service.
type NodeServiceStatus struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Healthy *bool  `json:"healthy,omitempty"`
	// Health is a short word for the health of the service: healthy, unhealthy or unknown.
	Health        string             `json:"health"`
	HealthMessage string             `json:"healthMessage,omitempty"`
	Events        []NodeServiceEvent `json:"events,omitempty"`
}

// NodeServiceEvent is one state change of a service.
type NodeServiceEvent struct {
	Message string      `json:"message"`
	State   string      `json:"state"`
	Time    metav1.Time `json:"time"`
}

// EtcdMember is a member of the etcd cluster, as the control plane node that answers sees it.
type EtcdMember struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Status EtcdMemberStatus `json:"status"`
}

// EtcdMemberStatus describes one etcd member.
type EtcdMemberStatus struct {
	ID         string   `json:"id"`
	Hostname   string   `json:"hostname"`
	Learner    bool     `json:"learner"`
	PeerURLs   []string `json:"peerURLs,omitempty"`
	ClientURLs []string `json:"clientURLs,omitempty"`
}

// Reboot asks a node to reboot.
type Reboot struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   RebootSpec   `json:"spec"`
	Status ActionStatus `json:"status,omitzero"`
}

// RebootSpec says which node reboots and how.
type RebootSpec struct {
	// NodeName is the Kubernetes name of the node to reboot.
	NodeName string `json:"nodeName"`
	// Mode is default, powercycle or force; empty means default.
	Mode string `json:"mode,omitempty"`
}

// Reset asks a node to wipe its disks and leave the cluster.
type Reset struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   ResetSpec   `json:"spec"`
	Status ResetStatus `json:"status,omitzero"`
}

// ResetSpec says which node is reset, what is wiped, and carries the confirmation.
type ResetSpec struct {
	// NodeName is the Kubernetes name of the node to reset.
	NodeName string `json:"nodeName"`
	// ConfirmNodeName must equal the hostname of the node, or the reset is refused.
	ConfirmNodeName string `json:"confirmNodeName"`
	// AllowQuorumLoss lets a reset go ahead when it would leave etcd without quorum.
	AllowQuorumLoss bool `json:"allowQuorumLoss,omitempty"`
	// Graceful cordons and drains the node and leaves etcd first; it is true when not set.
	Graceful *bool `json:"graceful,omitempty"`
	// Reboot reboots the node after the reset instead of shutting it down.
	Reboot bool `json:"reboot,omitempty"`
	// Mode is all, system-disk or user-disks; empty means all.
	Mode string `json:"mode,omitempty"`
	// SystemLabelsToWipe limits the wipe of the system disk to these volumes, such as STATE and EPHEMERAL.
	SystemLabelsToWipe []string `json:"systemLabelsToWipe,omitempty"`
	// UserDisksToWipe lists user disks to wipe, by device path.
	UserDisksToWipe []string `json:"userDisksToWipe,omitempty"`
}

// Upgrade asks a node to install another HeimdallOS version from an installer image and to
// reboot into it.
type Upgrade struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   UpgradeSpec   `json:"spec"`
	Status UpgradeStatus `json:"status,omitzero"`
}

// UpgradeSpec says which node is upgraded and to which installer image.
type UpgradeSpec struct {
	// NodeName is the Kubernetes name of the node to upgrade.
	NodeName string `json:"nodeName"`
	// Image is the installer image to install, such as ghcr.io/heimdallos/installer:v1.15.0-heimdall.3.
	Image string `json:"image"`
	// Stage writes the upgrade to the disk and applies it at the next reboot instead of rebooting now.
	Stage bool `json:"stage,omitempty"`
	// RebootMode is default or powercycle; empty means default.
	RebootMode string `json:"rebootMode,omitempty"`
	// AllowQuorumLoss lets the upgrade of a control plane node go ahead when etcd would lose
	// quorum while the node reboots.
	AllowQuorumLoss bool `json:"allowQuorumLoss,omitempty"`
}

// UpgradeStatus is the result of an upgrade request.
type UpgradeStatus struct {
	ActionStatus `json:",inline"`

	// FromVersion is the HeimdallOS version the node ran when it accepted the upgrade.
	FromVersion string `json:"fromVersion,omitempty"`
}

// ActionStatus is the result of creating an action.
type ActionStatus struct {
	// Phase is Accepted when the node started the action, DryRun for a server-side dry run.
	Phase string `json:"phase,omitempty"`
	// ActorID identifies the action in the node's event log.
	ActorID string `json:"actorID,omitempty"`
	Message string `json:"message,omitempty"`
}

// ResetStatus is the result of a reset: what is wiped and what happens to etcd.
type ResetStatus struct {
	ActionStatus `json:",inline"`

	// Wipes says what the reset wipes.
	Wipes string `json:"wipes,omitempty"`
	// Summary is the full description of the reset, the same text talosctl reset prints.
	Summary string           `json:"summary,omitempty"`
	Etcd    *ResetEtcdStatus `json:"etcd,omitempty"`
}

// ResetEtcdStatus is the effect of the reset on etcd.
type ResetEtcdStatus struct {
	Members   int      `json:"members"`
	Remaining int      `json:"remaining"`
	Quorum    int      `json:"quorum"`
	Removed   []string `json:"removed,omitempty"`
	Unchecked []string `json:"unchecked,omitempty"`
}

// KubernetesUpgrade upgrades the control plane components, kube-proxy, the kubelets and the
// bootstrap manifests of the cluster, as talosctl upgrade-k8s does.
type KubernetesUpgrade struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   KubernetesUpgradeSpec   `json:"spec"`
	Status KubernetesUpgradeStatus `json:"status,omitzero"`
}

// KubernetesUpgradeSpec has the options of talosctl upgrade-k8s.
type KubernetesUpgradeSpec struct {
	// ToVersion is the Kubernetes version to upgrade to, such as 1.38.1.
	ToVersion string `json:"toVersion"`
	// FromVersion is the version to upgrade from; when empty, the lowest version the control
	// plane components and kube-proxy run is used.
	FromVersion string `json:"fromVersion,omitempty"`
	// PrePullImages pulls the new control plane images on every control plane node before the
	// upgrade, and the kubelet image on every node; true when not set.
	PrePullImages *bool `json:"prePullImages,omitempty"`
	// UpgradeKubelet upgrades the kubelet on every node; true when not set.
	UpgradeKubelet *bool `json:"upgradeKubelet,omitempty"`
	// Endpoint is the Kubernetes API endpoint the upgrade reaches the cluster through, as
	// talosctl upgrade-k8s --endpoint: [https://]host[:port]. Empty means the cluster endpoint
	// of the machine configuration.
	Endpoint string `json:"endpoint,omitempty"`
	// Timeout bounds the whole upgrade once it is accepted; 1h when not set, at most 6h.
	Timeout *metav1.Duration `json:"timeout,omitempty"`
	// AllowDowngrade lets toVersion be lower than the version the cluster runs, such as a
	// release candidate of the release the cluster runs.
	AllowDowngrade bool `json:"allowDowngrade,omitempty"`

	// The image repositories, without a tag: the tag v<toVersion> is added. Empty means the
	// images talosctl uses.
	KubeletImage           string `json:"kubeletImage,omitempty"`
	APIServerImage         string `json:"apiServerImage,omitempty"`
	ControllerManagerImage string `json:"controllerManagerImage,omitempty"`
	SchedulerImage         string `json:"schedulerImage,omitempty"`
	ProxyImage             string `json:"proxyImage,omitempty"`

	// Manifests says how the bootstrap manifests are applied after the components are upgraded.
	Manifests KubernetesUpgradeManifests `json:"manifests,omitzero"`
}

// KubernetesUpgradeManifests are the options of the bootstrap manifest sync.
type KubernetesUpgradeManifests struct {
	// Force recreates objects whose immutable fields change.
	Force bool `json:"force,omitempty"`
	// NoPrune keeps objects that the new manifests no longer contain.
	NoPrune bool `json:"noPrune,omitempty"`
	// InventoryPolicy is MustMatch, AdoptIfNoInventory or AdoptAll; empty means AdoptIfNoInventory.
	InventoryPolicy string `json:"inventoryPolicy,omitempty"`
	// ReconcileTimeout is how long to wait for the applied objects to become ready; five minutes
	// when not set, and zero skips the wait.
	ReconcileTimeout *metav1.Duration `json:"reconcileTimeout,omitempty"`
}

// KubernetesUpgradeStatus is the progress and the result of a Kubernetes upgrade.
type KubernetesUpgradeStatus struct {
	// Phase is Accepted, Running, Succeeded or Failed, or for a server-side dry run DryRun
	// when every check ran and DryRunIncomplete when the checks did not finish in time.
	Phase   string `json:"phase,omitempty"`
	Message string `json:"message,omitempty"`

	FromVersion string `json:"fromVersion,omitempty"`
	ToVersion   string `json:"toVersion,omitempty"`
	// CurrentStep is the last line the upgrade logged.
	CurrentStep string `json:"currentStep,omitempty"`
	// LogLines counts every line the upgrade logged, including the oldest lines its record no
	// longer keeps; the log subresource returns the lines after a count with sinceLine.
	LogLines   int          `json:"logLines,omitempty"`
	StartTime  *metav1.Time `json:"startTime,omitempty"`
	FinishTime *metav1.Time `json:"finishTime,omitempty"`

	ControlPlaneNodes []string                 `json:"controlPlaneNodes,omitempty"`
	WorkerNodes       []string                 `json:"workerNodes,omitempty"`
	Images            *KubernetesUpgradeImages `json:"images,omitempty"`

	// Log holds the log lines of a server-side dry run. The log of an upgrade is its log subresource.
	Log []string `json:"log,omitempty"`
}

// KubernetesUpgradeImages are the images the upgrade installs.
type KubernetesUpgradeImages struct {
	Kubelet           string `json:"kubelet,omitempty"`
	APIServer         string `json:"apiServer"`
	ControllerManager string `json:"controllerManager"`
	Scheduler         string `json:"scheduler"`
	Proxy             string `json:"proxy"`
}

// Action phases.
const (
	PhaseAccepted = "Accepted"
	PhaseDryRun   = "DryRun"
	// Phases of a Kubernetes upgrade after it was accepted.
	PhaseRunning   = "Running"
	PhaseSucceeded = "Succeeded"
	PhaseFailed    = "Failed"
	// PhaseDryRunIncomplete is a dry run of a Kubernetes upgrade whose checks did not finish.
	PhaseDryRunIncomplete = "DryRunIncomplete"
)
