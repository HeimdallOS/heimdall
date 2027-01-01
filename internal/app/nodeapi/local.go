// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	goruntime "runtime"
	"sort"
	"strings"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"go.uber.org/zap"
	yaml "go.yaml.in/yaml/v4"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	sigsyaml "sigs.k8s.io/yaml"

	commonapi "github.com/siderolabs/talos/pkg/machinery/api/common"
	diagnosticsapi "github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	storageapi "github.com/siderolabs/talos/pkg/machinery/api/storage"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
	runtimeres "github.com/siderolabs/talos/pkg/machinery/resources/runtime"
	"github.com/siderolabs/talos/pkg/machinery/version"
)

// Annotations of objects generated from COSI resources.
const (
	annotationID        = Group + "/id"
	annotationNamespace = Group + "/namespace"
	annotationType      = Group + "/type"
)

// Machine is what nodeapi needs from machined on the node it runs on.
//
// The actions go through the same code as the node API calls, so a reboot or a reset
// requested through nodeapi behaves exactly like one requested with the node API.
type Machine interface {
	// Resources is the COSI state of the node.
	Resources() state.State
	// Services lists the system services.
	Services(ctx context.Context) ([]*machineapi.ServiceInfo, error)
	// ServiceLog opens the log of a system service. The log ends when ctx is done, and it fails
	// when the node refuses to read it.
	ServiceLog(ctx context.Context, id string, follow bool, tailLines int) (io.ReadCloser, error)
	// EtcdMembers lists the etcd members; it fails on a node which is not a control plane.
	EtcdMembers(ctx context.Context) ([]*machineapi.EtcdMember, error)
	// EtcdMemberStatus asks the etcd member at the client URL for its status and
	// returns an error when it does not answer or reports errors.
	EtcdMemberStatus(ctx context.Context, clientURL string) error
	// EtcdRemoveMember removes the member with the ID from the etcd cluster.
	EtcdRemoveMember(ctx context.Context, id uint64) error
	// EtcdDefragment defragments the etcd database of the node and returns when etcd is done.
	EtcdDefragment(ctx context.Context) error
	// EtcdDowngrade validates, enables or cancels a downgrade of the etcd cluster and returns the
	// version of the cluster.
	EtcdDowngrade(ctx context.Context, action, version string) (string, error)
	// Reboot starts a reboot and returns the actor ID of the request.
	Reboot(ctx context.Context, req *machineapi.RebootRequest) (string, error)
	// Reset starts a reset and returns the actor ID of the request.
	Reset(ctx context.Context, req *machineapi.ResetRequest) (string, error)
	// Upgrade starts an OS upgrade and returns the actor ID of the request.
	Upgrade(ctx context.Context, req *machineapi.UpgradeRequest) (string, error)
	// ImageList returns the images in the containerd cache for the given namespace.
	ImageList(ctx context.Context, inst *commonapi.ContainerdInstance) ([]*machineapi.ImageServiceListResponse, error)
	// PullImage pulls an OCI image into the given containerd namespace.
	PullImage(ctx context.Context, inst *commonapi.ContainerdInstance, ref string) error
	// EtcdAlarmDisarm disarms all etcd alarms and returns the list of disarmed alarms.
	EtcdAlarmDisarm(ctx context.Context) ([]*machineapi.EtcdMemberAlarm, error)
	// EtcdForfeitLeadership asks the local etcd member to give up leadership and returns
	// the hostname of the new leader.
	EtcdForfeitLeadership(ctx context.Context) (string, error)
	// Diagnostics returns a client for the network diagnostics service of the node.
	Diagnostics() diagnosticsapi.DiagnosticsClient
	// EtcdSnapshot streams a raw etcd snapshot to w.
	EtcdSnapshot(ctx context.Context, w io.Writer) error
	// Dmesg opens a stream of kernel messages.
	Dmesg(ctx context.Context, follow, tail bool) (io.ReadCloser, error)
	// PacketCapture starts a packet capture on the named interface.
	PacketCapture(ctx context.Context, iface string, promiscuous bool, snapLen uint32) (io.ReadCloser, error)
	// SupportBundle writes a zip archive that describes the state of the node to w, in a folder
	// called node. The archive itself lists what could not be collected.
	SupportBundle(ctx context.Context, node string, w io.Writer) error
	// ApplyConfiguration applies a machine configuration to the node.
	ApplyConfiguration(ctx context.Context, req *machineapi.ApplyConfigurationRequest) (*machineapi.ApplyConfiguration, error)
	// UploadEtcdSnapshot gives the node an etcd snapshot to recover from and returns its size.
	// When reading the snapshot fails, the node keeps nothing of it.
	UploadEtcdSnapshot(ctx context.Context, snapshot io.Reader) (int64, error)
	// RecoverEtcd starts etcd on this node from the uploaded snapshot.
	RecoverEtcd(ctx context.Context, skipHashCheck bool) error
	// WipeBlockDevices wipes the named block devices on the node.
	WipeBlockDevices(ctx context.Context, req *storageapi.BlockDeviceWipeRequest) error
}

// object is an API object as JSON-compatible values.
type object = map[string]any

// local answers requests about the node nodeapi runs on.
type local struct {
	machine Machine
	logger  *zap.Logger
}

// nodeName is the Kubernetes name of this node, which is also the prefix of the names of its objects.
// Before the node has a Kubernetes name, its hostname is used.
func (l *local) nodeName(ctx context.Context) (string, error) {
	nodename, err := safe.StateGetByID[*k8s.Nodename](ctx, l.machine.Resources(), k8s.NodenameID)
	if err == nil && nodename.TypedSpec().Nodename != "" {
		return nodename.TypedSpec().Nodename, nil
	}

	if err != nil && !state.IsNotFoundError(err) {
		return "", err
	}

	return l.hostname(ctx)
}

func (l *local) hostname(ctx context.Context) (string, error) {
	hostname, err := safe.StateGetByID[*network.HostnameStatus](ctx, l.machine.Resources(), network.HostnameID)
	if err != nil {
		return "", fmt.Errorf("failed to read the hostname: %w", err)
	}

	return hostname.TypedSpec().Hostname, nil
}

func (l *local) isControlPlane(ctx context.Context) (bool, error) {
	machineType, err := safe.StateGetByID[*config.MachineType](ctx, l.machine.Resources(), config.MachineTypeID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return false, nil
		}

		return false, err
	}

	return machineType.MachineType().IsControlPlane(), nil
}

// objectName is the name of the object id of node: "worker-1.eth0".
//
// Slashes, which COSI IDs of routes and addresses contain, cannot appear in a URL path segment,
// so they are written as "~".
func objectName(node, id string) string {
	return node + "." + strings.ReplaceAll(id, "/", "~")
}

// idOf returns the COSI ID in an object name of node, and false if the name belongs to another node.
func idOf(node, name string) (string, bool) {
	id, ok := strings.CutPrefix(name, node+".")
	if !ok || id == "" {
		return "", false
	}

	return strings.ReplaceAll(id, "~", "/"), true
}

func objectMeta(node, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:   name,
		Labels: map[string]string{NodeLabel: node},
	}
}

func toObject(v any) (object, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encoding %T: %w", v, err)
	}

	var obj object

	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("decoding %T as an object: %w", v, err)
	}

	return obj, nil
}

// list returns the objects of kind k on this node.
func (l *local) list(ctx context.Context, k *kind) ([]object, error) {
	node, err := l.nodeName(ctx)
	if err != nil {
		return nil, err
	}

	var items []object

	switch {
	case k.Definition != nil:
		items, err = l.listGenerated(ctx, node, k)
	case k.Plural == resourceNodeInfos:
		var info object

		info, err = l.nodeInfo(ctx, node)
		items = []object{info}
	case k.Plural == resourceNodeServices:
		items, err = l.services(ctx, node)
	case k.Plural == resourceEtcdMembers:
		items, err = l.etcdMembers(ctx, node)
	case k.Plural == resourceImages:
		items, err = l.listImages(ctx, node)
	default:
		return nil, errMethodNotSupported(k, verbList)
	}

	if err != nil {
		return nil, err
	}

	sort.Slice(items, func(i, j int) bool { return nameOf(items[i]) < nameOf(items[j]) })

	return items, nil
}

// get returns the object of kind k called name on this node.
func (l *local) get(ctx context.Context, k *kind, name string) (object, error) {
	items, err := l.list(ctx, k)
	if err != nil {
		return nil, err
	}

	for _, item := range items {
		if nameOf(item) == name {
			return item, nil
		}
	}

	return nil, errNotFound(k, name)
}

func nameOf(obj object) string {
	metadata, _ := obj[fieldMetadata].(map[string]any) //nolint:errcheck
	name, _ := metadata["name"].(string)               //nolint:errcheck

	return name
}

func nodeOf(obj object) string {
	metadata, _ := obj[fieldMetadata].(map[string]any) //nolint:errcheck
	labels, _ := metadata["labels"].(map[string]any)   //nolint:errcheck
	node, _ := labels[NodeLabel].(string)              //nolint:errcheck

	return node
}

func (l *local) nodeInfo(ctx context.Context, node string) (object, error) {
	st := l.machine.Resources()

	info := NodeInfo{
		APIVersion: GroupVersion,
		Kind:       "NodeInfo",
		ObjectMeta: objectMeta(node, node),
		Status: NodeInfoStatus{
			Version:     version.Tag,
			Arch:        goruntime.GOARCH,
			MachineType: "unknown",
		},
	}

	hostname, err := l.hostname(ctx)
	if err != nil {
		return nil, err
	}

	info.Status.Hostname = hostname

	machineType, err := safe.StateGetByID[*config.MachineType](ctx, st, config.MachineTypeID)

	switch {
	case err == nil:
		info.Status.MachineType = machineType.MachineType().String()
	case !state.IsNotFoundError(err):
		return nil, err
	}

	machineStatus, err := safe.StateGetByID[*runtimeres.MachineStatus](ctx, st, runtimeres.MachineStatusID)

	switch {
	case err == nil:
		status := machineStatus.TypedSpec()

		info.Status.Stage = status.Stage.String()
		info.Status.Ready = status.Status.Ready

		for _, c := range status.Status.UnmetConditions {
			info.Status.UnmetConditions = append(info.Status.UnmetConditions, UnmetCondition{Name: c.Name, Reason: c.Reason})
		}
	case !state.IsNotFoundError(err):
		return nil, err
	}

	return toObject(info)
}

func (l *local) services(ctx context.Context, node string) ([]object, error) {
	services, err := l.machine.Services(ctx)
	if err != nil {
		return nil, err
	}

	items := make([]object, 0, len(services))

	for _, svc := range services {
		status := NodeServiceStatus{
			ID:            svc.GetId(),
			State:         svc.GetState(),
			Health:        "unknown",
			HealthMessage: svc.GetHealth().GetLastMessage(),
		}

		if !svc.GetHealth().GetUnknown() {
			healthy := svc.GetHealth().GetHealthy()
			status.Healthy = &healthy

			if healthy {
				status.Health = "healthy"
			} else {
				status.Health = "unhealthy"
			}
		}

		for _, event := range svc.GetEvents().GetEvents() {
			status.Events = append(status.Events, NodeServiceEvent{
				Message: event.GetMsg(),
				State:   event.GetState(),
				Time:    metav1.NewTime(event.GetTs().AsTime()),
			})
		}

		obj, err := toObject(NodeService{
			APIVersion: GroupVersion,
			Kind:       "NodeService",
			ObjectMeta: objectMeta(node, objectName(node, svc.GetId())),
			Status:     status,
		})
		if err != nil {
			return nil, err
		}

		items = append(items, obj)
	}

	return items, nil
}

// serviceExists reports whether the node runs a system service with the ID.
func (l *local) serviceExists(ctx context.Context, id string) (bool, error) {
	services, err := l.machine.Services(ctx)
	if err != nil {
		return false, err
	}

	for _, svc := range services {
		if svc.GetId() == id {
			return true, nil
		}
	}

	return false, nil
}

// etcdMembers lists etcd members as this node sees them. Only control plane nodes run etcd;
// other nodes have no members to report.
func (l *local) etcdMembers(ctx context.Context, node string) ([]object, error) {
	controlPlane, err := l.isControlPlane(ctx)
	if err != nil {
		return nil, err
	}

	if !controlPlane {
		return nil, nil
	}

	members, err := l.machine.EtcdMembers(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list etcd members on node %q: %w", node, err)
	}

	items := make([]object, 0, len(members))

	for _, m := range members {
		obj, err := toObject(EtcdMember{
			APIVersion: GroupVersion,
			Kind:       "EtcdMember",
			ObjectMeta: objectMeta(node, m.GetHostname()),
			Status: EtcdMemberStatus{
				ID:         etcd.FormatMemberID(m.GetId()),
				Hostname:   m.GetHostname(),
				Learner:    m.GetIsLearner(),
				PeerURLs:   m.GetPeerUrls(),
				ClientURLs: m.GetClientUrls(),
			},
		})
		if err != nil {
			return nil, err
		}

		items = append(items, obj)
	}

	return items, nil
}

func (l *local) listGenerated(ctx context.Context, node string, k *kind) ([]object, error) {
	def := k.Definition

	list, err := l.machine.Resources().List(ctx, resource.NewMetadata(def.DefaultNamespace, def.Type, "", resource.VersionUndefined))
	if err != nil {
		return nil, fmt.Errorf("failed to list %s: %w", def.Type, err)
	}

	items := make([]object, 0, len(list.Items))

	for _, r := range list.Items {
		items = append(items, generatedObject(node, k, r))
	}

	return items, nil
}

// generatedObject translates a COSI resource: its spec becomes the spec of the object.
func generatedObject(node string, k *kind, r resource.Resource) object {
	md := r.Metadata()

	annotations := map[string]any{
		annotationID:        md.ID(),
		annotationNamespace: md.Namespace(),
		annotationType:      md.Type(),
	}

	obj := object{
		"apiVersion": GroupVersion,
		"kind":       k.Kind,
		fieldMetadata: map[string]any{
			"name":              objectName(node, md.ID()),
			"labels":            map[string]any{NodeLabel: node},
			"annotations":       annotations,
			"creationTimestamp": metav1.NewTime(md.Created()).UTC().Format("2006-01-02T15:04:05Z"),
		},
	}

	spec, err := specOf(r)
	if err != nil {
		annotations[Group+"/error"] = err.Error()
	} else {
		obj["spec"] = spec
	}

	return obj
}

// specOf converts the spec of a COSI resource to JSON values through its YAML form, which is
// the form talosctl prints and the print columns of the resource definition address.
func specOf(r resource.Resource) (any, error) {
	raw, err := yaml.Marshal(r.Spec())
	if err != nil {
		return nil, fmt.Errorf("failed to encode the spec of %s %s: %w", r.Metadata().Type(), r.Metadata().ID(), err)
	}

	asJSON, err := sigsyaml.YAMLToJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("failed to convert the spec of %s %s: %w", r.Metadata().Type(), r.Metadata().ID(), err)
	}

	var spec any

	if err := json.Unmarshal(asJSON, &spec); err != nil {
		return nil, fmt.Errorf("decoding the spec of %s %s: %w", r.Metadata().Type(), r.Metadata().ID(), err)
	}

	return spec, nil
}
