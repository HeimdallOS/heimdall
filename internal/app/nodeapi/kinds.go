// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/cosi-project/runtime/pkg/resource/meta"
	"github.com/cosi-project/runtime/pkg/resource/meta/spec"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/siderolabs/talos/pkg/machinery/role"
)

// Verbs.
const (
	verbGet    = "get"
	verbList   = "list"
	verbCreate = "create"
)

// Names of the resources written by hand.
const (
	resourceNodeInfos        = "nodeinfos"
	resourceNodeServices     = "nodeservices"
	resourceEtcdMembers      = "etcdmembers"
	resourceImagePulls       = "imagepulls"
	resourceReboots          = "reboots"
	resourceResets           = "resets"
	resourceUpgrades         = "upgrades"
	resourceImages           = "images"
	resourceEtcdAlarmDisarms = "etcdalarmsdisarm"
	resourceEtcdForfeits     = "etcdforfeits"
	resourceDiagnostics      = "diagnostics"
	resourceEtcdSnapshots    = "etcdsnapshots"
	resourceKernelLogs       = "kernellogs"
	resourcePacketCaptures   = "packetcaptures"
	resourceSupportBundles   = "supportbundles"
	resourceEtcdRemovals     = "etcdremovals"
	resourceEtcdDefragments  = "etcddefragments"
	resourceEtcdDowngrades   = "etcddowngrades"
	resourceMachineConfigs   = "machineconfigs"
	resourceEtcdRecoveries   = "etcdrecoveries"
	resourceWipes            = "wipes"

	subresourceLog        = "log"
	subresourcePing       = "ping"
	subresourceTraceroute = "traceroute"
	subresourceResolve    = "resolve"
	subresourceSnapshot   = "snapshot"
	subresourceStream     = "stream"  // kernellogs
	subresourceCapture    = "capture" // packetcaptures
	subresourceArchive    = "archive"
)

// column is one column of the table kubectl prints.
type column struct {
	Name string
	// JSONPath is evaluated against the object, or against its spec when OnSpec is set.
	JSONPath string
	// OnSpec is set for the columns COSI resource definitions declare, which address the spec.
	OnSpec bool
	// Priority 0 columns are always shown, priority 1 columns only with -o wide.
	Priority int32
}

// kind is one resource of the API group.
type kind struct {
	Plural        string
	Singular      string
	Kind          string
	ShortNames    []string
	Verbs         []string
	HasLog        bool
	HasPing       bool
	HasTraceroute bool
	HasResolve    bool
	HasSnapshot   bool
	HasStream     bool // kernellogs
	HasCapture    bool // packetcaptures
	// HasArchive kinds serve a zip archive in the subresource archive. It shows the logs of the
	// node and of the system pods, so it needs the operator role.
	HasArchive bool
	// TakesSnapshot kinds accept an etcd snapshot, uploaded to the subresource snapshot.
	TakesSnapshot bool
	// DirectOnly kinds are refused when the request comes through kube-apiserver.
	DirectOnly bool
	// ClusterWide resources describe the cluster rather than a node, such as etcd members:
	// a control plane answers them itself instead of asking every node.
	ClusterWide bool
	Columns     []column

	// Definition is set for resources generated from COSI resource definitions.
	Definition *spec.ResourceDefinitionSpec
}

func (k *kind) allows(verb string) bool {
	return slices.Contains(k.Verbs, verb)
}

// allowsSubresource reports whether the kind has the given subresource.
func (k *kind) allowsSubresource(sub string) bool {
	return slices.Contains(k.subresources(), sub)
}

// adminActions need the admin role; every other action needs the operator role.
var adminActions = []string{
	resourceResets,
	resourceUpgrades,
	resourceEtcdForfeits,
	resourceEtcdRemovals,
	resourceEtcdDowngrades,
	resourceMachineConfigs,
	resourceEtcdRecoveries,
	resourceWipes,
}

// operatorSubresources are not for readers: they send traffic from the node, or show data such as the
// content of etcd, the logs of the system or the packets on an interface.
var operatorSubresources = []string{
	subresourcePing,
	subresourceTraceroute,
	subresourceResolve,
	subresourceSnapshot,
	subresourceStream,
	subresourceCapture,
	subresourceArchive,
}

// nodeRole is the node API role a request needs on the node, and the role a control plane
// forwards a request with: never more than the request needs.
func (k *kind) nodeRole(verb string, subresource ...string) role.Role {
	forOperators := slices.ContainsFunc(subresource, func(sub string) bool {
		return slices.Contains(operatorSubresources, sub)
	})

	switch {
	case verb == verbCreate && slices.Contains(adminActions, k.Plural):
		return role.Admin
	case verb == verbCreate || forOperators:
		return role.Operator
	default:
		return role.Reader
	}
}

func (k *kind) apiResource() metav1.APIResource {
	return metav1.APIResource{
		Name:         k.Plural,
		SingularName: k.Singular,
		Namespaced:   false,
		Kind:         k.Kind,
		Verbs:        k.Verbs,
		ShortNames:   k.ShortNames,
		Categories:   []string{"heimdall"},
	}
}

var readVerbs = []string{verbGet, verbList}

// handwrittenKinds are served by code in this package; generated kinds never take their names.
func handwrittenKinds() []*kind {
	return slices.Concat(readKinds(), subresourceKinds(), nodeActionKinds(), etcdActionKinds())
}

// readKinds are read with kubectl get.
func readKinds() []*kind {
	return []*kind{
		{
			Plural:   resourceNodeInfos,
			Singular: "nodeinfo",
			Kind:     "NodeInfo",
			Verbs:    readVerbs,
			Columns: []column{
				{Name: "Type", JSONPath: "{.status.machineType}"},
				{Name: "Version", JSONPath: "{.status.version}"},
				{Name: "Stage", JSONPath: "{.status.stage}"},
				{Name: "Ready", JSONPath: "{.status.ready}"},
				{Name: "Arch", JSONPath: "{.status.arch}", Priority: 1},
			},
		},
		{
			Plural:   resourceNodeServices,
			Singular: "nodeservice",
			Kind:     "NodeService",
			Verbs:    readVerbs,
			HasLog:   true,
			Columns: []column{
				{Name: "Service", JSONPath: "{.status.id}"},
				{Name: "State", JSONPath: "{.status.state}"},
				{Name: "Health", JSONPath: "{.status.health}"},
				{Name: "Message", JSONPath: "{.status.healthMessage}", Priority: 1},
			},
		},
		{
			Plural:      resourceEtcdMembers,
			Singular:    "etcdmember",
			Kind:        "EtcdMember",
			Verbs:       readVerbs,
			ClusterWide: true,
			Columns: []column{
				{Name: "ID", JSONPath: "{.status.id}"},
				{Name: "Hostname", JSONPath: "{.status.hostname}"},
				{Name: "Learner", JSONPath: "{.status.learner}"},
				{Name: "Peer URLs", JSONPath: "{.status.peerURLs}", Priority: 1},
			},
		},
		{
			// diagnostics is a COSI-generated read-only resource that also serves
			// network check subresources (ping, traceroute, resolve). It is listed
			// here to add the subresource flags; list() delegates to listGenerated
			// so kubectl get diagnostics still works.
			Plural:        resourceDiagnostics,
			Singular:      "diagnostic",
			Kind:          "Diagnostic",
			Verbs:         readVerbs,
			HasPing:       true,
			HasTraceroute: true,
			HasResolve:    true,
		},
		{
			Plural:   resourceImages,
			Singular: "image",
			Kind:     "Image",
			Verbs:    readVerbs,
			Columns: []column{
				{Name: "Namespace", JSONPath: "{.status.namespace}"},
				{Name: "Name", JSONPath: "{.status.name}"},
				{Name: "Size", JSONPath: "{.status.size}"},
				{Name: "Digest", JSONPath: "{.status.digest}", Priority: 1},
			},
		},
	}
}

// subresourceKinds are only served through a subresource.
func subresourceKinds() []*kind {
	return []*kind{
		{
			Plural:   resourceEtcdSnapshots,
			Singular: "etcdsnapshot",
			Kind:     "EtcdSnapshot",
			// EtcdSnapshot streams binary data via a subresource; the top-level resource
			// lists metadata only.
			Verbs:       []string{},
			HasSnapshot: true,
		},
		{
			Plural:    resourceKernelLogs,
			Singular:  "kernellog",
			Kind:      "KernelLog",
			Verbs:     []string{},
			HasStream: true,
		},
		{
			Plural:     resourcePacketCaptures,
			Singular:   "packetcapture",
			Kind:       "PacketCapture",
			Verbs:      []string{},
			HasCapture: true,
		},
		{
			Plural:     resourceSupportBundles,
			Singular:   "supportbundle",
			Kind:       "SupportBundle",
			Verbs:      []string{},
			HasArchive: true,
		},
	}
}

// nodeActionKinds are actions on a node.
func nodeActionKinds() []*kind {
	return []*kind{
		{
			Plural:   resourceImagePulls,
			Singular: "imagepull",
			Kind:     "ImagePull",
			Verbs:    []string{verbCreate},
		},
		{
			Plural:   resourceMachineConfigs,
			Singular: "machineconfig",
			Kind:     "MachineConfig",
			Verbs:    []string{verbCreate},
		},
		{
			Plural:   resourceWipes,
			Singular: "wipe",
			Kind:     "Wipe",
			Verbs:    []string{verbCreate},
		},
		{
			Plural:   resourceReboots,
			Singular: "reboot",
			Kind:     "Reboot",
			Verbs:    []string{verbCreate},
		},
		{
			Plural:   resourceResets,
			Singular: "reset",
			Kind:     "Reset",
			Verbs:    []string{verbCreate},
		},
		{
			Plural:   resourceUpgrades,
			Singular: "upgrade",
			Kind:     "Upgrade",
			Verbs:    []string{verbCreate},
		},
	}
}

// etcdActionKinds are actions on etcd.
func etcdActionKinds() []*kind {
	return []*kind{
		{
			Plural:      resourceEtcdAlarmDisarms,
			Singular:    "etcdalarm",
			Kind:        "EtcdAlarmDisarm",
			Verbs:       []string{verbCreate},
			ClusterWide: true,
		},
		{
			Plural:      resourceEtcdForfeits,
			Singular:    "etcdforfeit",
			Kind:        "EtcdForfeitLeadership",
			Verbs:       []string{verbCreate},
			ClusterWide: true,
		},
		{
			Plural:   resourceEtcdRemovals,
			Singular: "etcdremoval",
			Kind:     "EtcdRemoval",
			Verbs:    []string{verbCreate},
		},
		{
			Plural:   resourceEtcdDefragments,
			Singular: "etcddefragment",
			Kind:     "EtcdDefragment",
			Verbs:    []string{verbCreate},
		},
		{
			Plural:   resourceEtcdDowngrades,
			Singular: "etcddowngrade",
			Kind:     "EtcdDowngrade",
			Verbs:    []string{verbCreate},
		},
		{
			Plural:        resourceEtcdRecoveries,
			Singular:      "etcdrecovery",
			Kind:          "EtcdRecovery",
			Verbs:         []string{verbCreate},
			TakesSnapshot: true,
			DirectOnly:    true,
		},
	}
}

// pluralOf returns the resource name of a COSI resource type: the first part of the type, in lower case.
//
// "LinkStatuses.net.talos.dev" is served as "linkstatuses".
func pluralOf(typ string) string {
	first, _, _ := strings.Cut(typ, ".")

	return strings.ToLower(first)
}

// kinds returns every resource of the group: the hand-written ones and one per COSI resource type
// which is not sensitive. Names are unique; a COSI type whose name is taken is left out.
func kinds(ctx context.Context, st state.State) ([]*kind, error) {
	result := handwrittenKinds()

	taken := map[string]struct{}{}

	for _, k := range result {
		// Do not mark handwritten kinds that need a COSI ResourceDefinition as taken;
		// the generated kind supplies the Definition, which the copy loop below moves over.
		if k.HasPing || k.HasTraceroute || k.HasResolve {
			continue
		}
		taken[k.Plural] = struct{}{}
	}

	definitions, err := safe.StateListAll[*meta.ResourceDefinition](ctx, st)
	if err != nil {
		return nil, fmt.Errorf("failed to list resource definitions: %w", err)
	}

	var generated []*kind

	for def := range definitions.All() {
		k := generatedKind(def.TypedSpec())
		if k == nil {
			continue
		}

		if _, ok := taken[k.Plural]; ok {
			continue
		}

		taken[k.Plural] = struct{}{}

		generated = append(generated, k)
	}

	// a short name may only point to one resource
	shortNames := map[string]int{}

	for _, k := range generated {
		for _, s := range k.ShortNames {
			shortNames[s]++
		}
	}

	for _, k := range generated {
		k.ShortNames = slices.DeleteFunc(k.ShortNames, func(s string) bool {
			_, isPlural := taken[s]

			return isPlural || shortNames[s] > 1
		})
	}

	return append(result, mergeDefinitions(result, generated)...), nil
}
func generatedKind(def *spec.ResourceDefinitionSpec) *kind {
	if def.Sensitivity == meta.Sensitive {
		return nil
	}

	plural := pluralOf(def.Type)
	if plural == "" {
		return nil
	}

	k := &kind{
		Plural:     plural,
		Singular:   strings.ToLower(def.DisplayType),
		Kind:       def.DisplayType,
		Verbs:      readVerbs,
		Definition: def,
	}

	for _, alias := range def.Aliases {
		alias = strings.ToLower(alias)

		if alias != k.Plural && alias != k.Singular && !slices.Contains(k.ShortNames, alias) {
			k.ShortNames = append(k.ShortNames, alias)
		}
	}

	k.Columns = append(k.Columns, column{Name: "ID", JSONPath: "{.metadata.annotations.node\\.heimdallos\\.dev/id}"})

	for _, c := range def.PrintColumns {
		k.Columns = append(k.Columns, column{Name: c.Name, JSONPath: c.JSONPath, OnSpec: true})
	}

	return k
}

func findKind(all []*kind, plural string) *kind {
	for _, k := range all {
		if k.Plural == plural {
			return k
		}
	}

	return nil
}

// subresourceNeedsCreate reports whether accessing this subresource should use verbCreate in
// SAR checks. The ClusterRoles grant "create" on operator-only subresources to operators and
// admins, but not to readers. nodeapi asks SAR for create on such subresources so that readers
// (who have get on "*") are still denied.
func (k *kind) subresourceNeedsCreate(sub string) bool {
	return k.nodeRole("", sub) != role.Reader
}

// mergeDefinitions gives every handwritten kind the COSI definition of the generated kind with the
// same name, and returns the generated kinds which are left.
func mergeDefinitions(handwritten, generated []*kind) []*kind {
	byPlural := make(map[string]*kind, len(handwritten))
	for _, k := range handwritten {
		byPlural[k.Plural] = k
	}

	rest := make([]*kind, 0, len(generated))

	for _, k := range generated {
		if h, ok := byPlural[k.Plural]; ok {
			h.Definition = k.Definition

			continue
		}

		rest = append(rest, k)
	}

	return rest
}

// subresources returns the names of the subresources the kind serves.
func (k *kind) subresources() []string {
	var names []string

	for _, sub := range []struct {
		name   string
		served bool
	}{
		{subresourceLog, k.HasLog},
		{subresourcePing, k.HasPing},
		{subresourceTraceroute, k.HasTraceroute},
		{subresourceResolve, k.HasResolve},
		{subresourceSnapshot, k.HasSnapshot},
		{subresourceStream, k.HasStream},
		{subresourceCapture, k.HasCapture},
		{subresourceArchive, k.HasArchive},
	} {
		if sub.served {
			names = append(names, sub.name)
		}
	}

	return names
}
