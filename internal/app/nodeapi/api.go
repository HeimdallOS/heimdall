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

// EtcdRecovery starts etcd on a control plane node from a snapshot that was uploaded to the
// subresource snapshot before.
type EtcdRecovery struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   EtcdRecoverySpec `json:"spec"`
	Status ActionStatus     `json:"status,omitzero"`
}

// EtcdRecoverySpec says which node starts etcd from the snapshot, and carries the confirmation.
type EtcdRecoverySpec struct {
	// NodeName is the Kubernetes name of the control plane node to start etcd on.
	NodeName string `json:"nodeName"`
	// ConfirmNodeName must equal the hostname of the node, or the recovery is refused.
	ConfirmNodeName string `json:"confirmNodeName"`
	// SkipHashCheck accepts a snapshot without a checksum, such as a copy of the database file
	// from an etcd data directory.
	SkipHashCheck bool `json:"skipHashCheck,omitempty"`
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

// Action phases.
const (
	PhaseAccepted = "Accepted"
	PhaseDryRun   = "DryRun"
)

// Image is one image in the containerd cache of a node.
type Image struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Status            ImageStatus `json:"status,omitzero"`
}

// ImageStatus describes a cached image.
type ImageStatus struct {
	// Name is the fully-qualified image reference.
	Name string `json:"name"`
	// Digest is the content-addressable digest of the image.
	Digest string `json:"digest"`
	// Size is the compressed size of the image in bytes.
	Size int64 `json:"size"`
	// Namespace is the containerd namespace the image lives in: cri or system.
	Namespace string `json:"namespace"`
}

// ImagePull asks the node to pull an OCI image into the CRI.
// kubectl create -f imagepull.yaml  (equivalent of talosctl image pull).
type ImagePull struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Spec              ImagePullSpec   `json:"spec"`
	Status            ImagePullStatus `json:"status,omitzero"`
}

// ImagePullSpec names the image to pull.
type ImagePullSpec struct {
	// NodeName is the name of the node that pulls the image.
	NodeName string `json:"nodeName"`
	// Image is the fully-qualified OCI image reference (e.g. docker.io/library/nginx:1.25).
	Image string `json:"image"`
	// Namespace is the containerd namespace to pull into: cri (default) or system.
	Namespace string `json:"namespace,omitempty"`
}

// ImagePullStatus reports whether the pull was accepted.
type ImagePullStatus struct {
	ActionStatus `json:",inline"`
}

// EtcdAlarmDisarm asks a control plane node to disarm all etcd alarms.
// kubectl create -f etcdalarm-disarm.yaml.
type EtcdAlarmDisarm struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Spec              EtcdAlarmDisarmSpec   `json:"spec"`
	Status            EtcdAlarmDisarmStatus `json:"status,omitzero"`
}

// EtcdAlarmDisarmSpec names the control plane node to disarm alarms on.
type EtcdAlarmDisarmSpec struct {
	// NodeName is the control plane node to send the disarm to.
	NodeName string `json:"nodeName"`
}

// EtcdAlarmDisarmStatus reports which alarms were disarmed.
type EtcdAlarmDisarmStatus struct {
	ActionStatus `json:",inline"`
	// Alarms lists the alarms that were disarmed, by member ID and type.
	Alarms []EtcdAlarmEntry `json:"alarms,omitempty"`
}

// EtcdAlarmEntry is one alarm that was disarmed.
type EtcdAlarmEntry struct {
	// MemberID is the ID in hex, as kubectl get etcdmembers shows it.
	MemberID string `json:"memberID"`
	Alarm    string `json:"alarm"`
}

// EtcdForfeitLeadership asks the local etcd member to give up leadership.
// kubectl create -f etcd-forfeit-leadership.yaml.
type EtcdForfeitLeadership struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Spec              EtcdForfeitLeadershipSpec   `json:"spec"`
	Status            EtcdForfeitLeadershipStatus `json:"status,omitzero"`
}

// EtcdForfeitLeadershipSpec names the control plane node to forfeit leadership on.
type EtcdForfeitLeadershipSpec struct {
	// NodeName is the control plane node to send the forfeit to.
	NodeName string `json:"nodeName"`
}

// EtcdForfeitLeadershipStatus reports the new leader after the forfeit.
type EtcdForfeitLeadershipStatus struct {
	ActionStatus `json:",inline"`
	// NewLeader is the hostname of the etcd member that became leader.
	NewLeader string `json:"newLeader,omitempty"`
}

// EtcdRemoval removes a member from the etcd cluster. It is meant for a member whose node is gone; a
// node that still runs leaves the cluster with a reset.
type EtcdRemoval struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   EtcdRemovalSpec   `json:"spec"`
	Status EtcdRemovalStatus `json:"status,omitzero"`
}

// EtcdRemovalSpec names the member to remove and the node that removes it.
type EtcdRemovalSpec struct {
	// NodeName is the control plane node that carries the removal out, not the node of the member.
	NodeName string `json:"nodeName"`
	// MemberID is the ID of the member in hex, as kubectl get etcdmembers shows it.
	MemberID string `json:"memberID"`
}

// EtcdRemovalStatus reports the result.
type EtcdRemovalStatus struct {
	ActionStatus `json:",inline"`
	// Hostname is the hostname of the removed member.
	Hostname string `json:"hostname,omitempty"`
}

// EtcdDefragment releases the unused space in the etcd database of a node. The member doesn't answer
// while it runs, so defragment one node at a time.
type EtcdDefragment struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   EtcdDefragmentSpec `json:"spec"`
	Status ActionStatus       `json:"status,omitzero"`
}

// EtcdDefragmentSpec names the node.
type EtcdDefragmentSpec struct {
	// NodeName is the control plane node whose database is defragmented.
	NodeName string `json:"nodeName"`
}

// EtcdDowngrade prepares the etcd cluster for a downgrade to an older version, or cancels that.
type EtcdDowngrade struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   EtcdDowngradeSpec   `json:"spec"`
	Status EtcdDowngradeStatus `json:"status,omitzero"`
}

// EtcdDowngradeSpec describes the downgrade.
type EtcdDowngradeSpec struct {
	// NodeName is the control plane node that passes the request to etcd. The downgrade is for the
	// whole etcd cluster.
	NodeName string `json:"nodeName"`
	// Action is validate, enable or cancel.
	Action string `json:"action"`
	// Version is the etcd version to downgrade to. It is required unless the action is cancel.
	Version string `json:"version,omitempty"`
}

// EtcdDowngradeStatus reports the result.
type EtcdDowngradeStatus struct {
	ActionStatus `json:",inline"`
	// ClusterVersion is the version of the etcd cluster.
	ClusterVersion string `json:"clusterVersion,omitempty"`
}

// MachineConfig applies a machine configuration to a node.
// kubectl create -f machineconfig.yaml  (equivalent of talosctl apply-config).
type MachineConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Spec              MachineConfigSpec   `json:"spec"`
	Status            MachineConfigStatus `json:"status,omitzero"`
}

// MachineConfigSpec describes the configuration to apply and how to apply it.
type MachineConfigSpec struct {
	// NodeName is the name of the node to apply the configuration to.
	NodeName string `json:"nodeName"`
	// Data is the full machine configuration in YAML or JSON format.
	Data string `json:"data,omitempty"`
	// Mode controls when the configuration takes effect.
	// auto (default) and no-reboot: save it and apply it at once, without a reboot.
	// staged: save it and apply it at the next reboot.
	// try: apply it at once without saving it, and go back after TryModeTimeout.
	Mode string `json:"mode,omitempty"`
	// TryModeTimeout is how long the configuration stays in the mode try, one minute by default.
	// It is refused in the other modes.
	TryModeTimeout string `json:"tryModeTimeout,omitempty"`
}

// MachineConfigStatus reports the result of an apply.
type MachineConfigStatus struct {
	ActionStatus `json:",inline"`
	// Warnings lists the validation warnings the node reported.
	Warnings []string `json:"warnings,omitempty"`
	// ModeDetails is the human-readable explanation of which mode was used.
	ModeDetails string `json:"modeDetails,omitempty"`
}

// Wipe erases one or more block devices on a node.
// kubectl create -f wipe.yaml  (equivalent of talosctl wipe disk).
type Wipe struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Spec              WipeSpec   `json:"spec"`
	Status            WipeStatus `json:"status,omitzero"`
}

// WipeSpec names the block devices to wipe and the wipe method to use.
type WipeSpec struct {
	// NodeName is the name of the node whose devices are wiped.
	NodeName string `json:"nodeName"`
	// ConfirmNodeName must equal the hostname of the node, or the wipe is refused.
	// It is required to avoid accidentally wiping the wrong node.
	ConfirmNodeName string `json:"confirmNodeName"`
	// Devices is the list of block device names to wipe (e.g. "vda", "sda5").
	// The /dev/ prefix must be omitted.
	Devices []string `json:"devices"`
	// Method is the wipe method: fast (default) or zeroes.
	Method string `json:"method,omitempty"`
}

// WipeStatus reports which devices were wiped.
type WipeStatus struct {
	ActionStatus `json:",inline"`
	// Wiped lists the device names that were wiped.
	Wiped []string `json:"wiped,omitempty"`
}
