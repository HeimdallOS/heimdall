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
	resourceNodeInfos      = "nodeinfos"
	resourceNodeServices   = "nodeservices"
	resourceEtcdMembers    = "etcdmembers"
	resourceReboots        = "reboots"
	resourceResets         = "resets"
	resourceUpgrades       = "upgrades"
	resourceKernelLogs     = "kernellogs"
	resourcePacketCaptures = "packetcaptures"
	resourceNodeFiles      = "nodefiles"

	subresourceLog     = "log"
	subresourceStream  = "stream"  // kernellogs
	subresourceCapture = "capture" // packetcaptures
	subresourceList    = "list"    // nodefiles
	subresourceRead    = "read"    // nodefiles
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
	Plural      string
	Singular    string
	Kind        string
	ShortNames  []string
	Verbs       []string
	HasLog      bool
	HasStream   bool // kernellogs
	HasCapture  bool // packetcaptures
	HasFileList bool // nodefiles /list
	HasFileRead bool // nodefiles /read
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

// nodeRole is the node API role a request needs on the node, and the role a control plane
// forwards a request with: never more than the request needs.
func (k *kind) nodeRole(verb string) role.Role {
	switch {
	case k.HasFileList || k.HasFileRead:
		// Node files expose the machine configuration and other sensitive files; admin required.
		return role.Admin
	case k.HasStream || k.HasCapture:
		// Kernel log and packet capture send traffic from / expose node data; operator required.
		return role.Operator
	case verb != verbCreate:
		return role.Reader
	case k.Plural == resourceResets || k.Plural == resourceUpgrades:
		return role.Admin
	default:
		return role.Operator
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
			Plural:      resourceNodeFiles,
			Singular:    "nodefile",
			Kind:        "NodeFile",
			Verbs:       []string{},
			HasFileList: true,
			HasFileRead: true,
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

	return append(result, generated...), nil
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

// allowsSubresource reports whether the kind has the given subresource.
func (k *kind) allowsSubresource(sub string) bool {
	switch sub {
	case subresourceLog:
		return k.HasLog
	case subresourceStream:
		return k.HasStream
	case subresourceCapture:
		return k.HasCapture
	case subresourceList:
		return k.HasFileList
	case subresourceRead:
		return k.HasFileRead
	}
	return false
}

// subresourceNeedsCreate reports whether accessing this subresource should use verbCreate in
// SAR checks. The ClusterRoles grant "create" on operator-only subresources to operators and
// admins, but not to readers. nodeapi asks SAR for create on such subresources so that readers
// (who have get on "*") are still denied.
func (k *kind) subresourceNeedsCreate(_ string) bool {
	return k.nodeRole(verbGet) != role.Reader
}

// subresourceResources returns the subresource name→verbs pairs to include in apiResourceList.
func (k *kind) subresourceResources() map[string][]string {
	m := map[string][]string{}
	if k.HasLog {
		m[subresourceLog] = []string{verbGet}
	}
	if k.HasStream {
		m[subresourceStream] = []string{verbGet}
	}
	if k.HasCapture {
		m[subresourceCapture] = []string{verbGet}
	}
	if k.HasFileList {
		m[subresourceList] = []string{verbGet}
	}
	if k.HasFileRead {
		m[subresourceRead] = []string{verbGet}
	}
	return m
}
