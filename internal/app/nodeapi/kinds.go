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
	resourceEtcdRecoveries   = "etcdrecoveries"
	resourceWipes            = "wipes"

	// kube-apiserver ends a request after 60 seconds, or after the time in its parameter "timeout",
	// unless the subresource is one of attach, exec, log, portforward and proxy. The list is part of
	// kube-apiserver, so whatever may take longer is served under one of these names.
	subresourceLog   = "log"
	subresourceProxy = "proxy"

	subresourceArchive  = "archive"
	subresourceSnapshot = "snapshot" // the upload for a recovery, which doesn't go through kube-apiserver

	checkPing       = "ping"
	checkTraceroute = "traceroute"
	checkResolve    = "resolve"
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
	Plural     string
	Singular   string
	Kind       string
	ShortNames []string
	Verbs      []string
	// HasLog kinds stream text in the subresource log.
	HasLog bool
	// HasProxy kinds stream their content in the subresource proxy.
	HasProxy bool
	// ProxyPaths are the names of which one must follow the subresource proxy, as in proxy/ping.
	// Nothing may follow it if there are none.
	ProxyPaths []string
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

// allowsProxyPath reports whether path may follow the subresource.
func (k *kind) allowsProxyPath(sub, path string) bool {
	if sub == subresourceProxy && len(k.ProxyPaths) > 0 {
		return slices.Contains(k.ProxyPaths, path)
	}

	return path == ""
}

// adminActions need the admin role; every other action needs the operator role.
var adminActions = []string{
	resourceResets,
	resourceUpgrades,
	resourceEtcdForfeits,
	resourceEtcdRemovals,
	resourceEtcdDowngrades,
	resourceEtcdRecoveries,
	resourceWipes,
}

// operatorSubresources are not for readers: they send traffic from the node, or show data such as the
// content of etcd, the logs of the system or the packets on an interface. The same name can be open to
// readers on another resource, as the log of nodeservices is.
var operatorSubresources = []string{
	resourceDiagnostics + "/" + subresourceProxy,
	resourceKernelLogs + "/" + subresourceLog,
	resourcePacketCaptures + "/" + subresourceProxy,
	resourceSupportBundles + "/" + subresourceArchive,
}

// adminSubresources are only for admins. A snapshot of etcd has every Secret of the cluster in it.
var adminSubresources = []string{
	resourceEtcdSnapshots + "/" + subresourceProxy,
}

// nodeRole is the node API role a request needs on the node, and the role a control plane
// forwards a request with: never more than the request needs.
func (k *kind) nodeRole(verb string, subresource ...string) role.Role {
	forOperators := slices.ContainsFunc(subresource, func(sub string) bool {
		return slices.Contains(operatorSubresources, k.Plural+"/"+sub)
	})
	forAdmins := slices.ContainsFunc(subresource, func(sub string) bool {
		return slices.Contains(adminSubresources, k.Plural+"/"+sub)
	})

	switch {
	case forAdmins, verb == verbCreate && slices.Contains(adminActions, k.Plural):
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
			// network checks (proxy/ping, proxy/traceroute, proxy/resolve). It is listed
			// here to add the subresource; list() delegates to listGenerated
			// so kubectl get diagnostics still works.
			Plural:     resourceDiagnostics,
			Singular:   "diagnostic",
			Kind:       "Diagnostic",
			Verbs:      readVerbs,
			HasProxy:   true,
			ProxyPaths: []string{checkPing, checkTraceroute, checkResolve},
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
			Verbs:    []string{},
			HasProxy: true,
		},
		{
			Plural:   resourceKernelLogs,
			Singular: "kernellog",
			Kind:     "KernelLog",
			Verbs:    []string{},
			HasLog:   true,
		},
		{
			Plural:   resourcePacketCaptures,
			Singular: "packetcapture",
			Kind:     "PacketCapture",
			Verbs:    []string{},
			HasProxy: true,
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
		if k.Plural == resourceDiagnostics {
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
		{subresourceProxy, k.HasProxy},
		{subresourceArchive, k.HasArchive},
	} {
		if sub.served {
			names = append(names, sub.name)
		}
	}

	return names
}
