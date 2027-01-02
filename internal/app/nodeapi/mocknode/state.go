// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"github.com/cosi-project/runtime/pkg/state/registry"

	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/nethelpers"
	"github.com/siderolabs/talos/pkg/machinery/resources"
	"github.com/siderolabs/talos/pkg/machinery/resources/block"
	clusterres "github.com/siderolabs/talos/pkg/machinery/resources/cluster"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
	runtimeres "github.com/siderolabs/talos/pkg/machinery/resources/runtime"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

// newState returns the resources of a node: the types of a real node, and values for what nodeapi
// needs and for a few resources to look at.
func newState(ctx context.Context, name string, machineType machine.Type, c *cluster) (state.State, error) {
	st := state.WrapCore(inmem.NewState())

	if err := registerTypes(ctx, st); err != nil {
		return nil, err
	}

	values := nodeResources(name, machineType)

	certificates, err := nodeCertificates(name, machineType, c)
	if err != nil {
		return nil, err
	}

	for _, r := range append(values, certificates...) {
		if err = st.Create(ctx, r); err != nil {
			return nil, fmt.Errorf("creating the resource %s: %w", r.Metadata(), err)
		}
	}

	return st, nil
}

// registerTypes registers what machined registers on a node.
func registerTypes(ctx context.Context, st state.State) error {
	namespaces := registry.NewNamespaceRegistry(st)
	if err := namespaces.RegisterDefault(ctx); err != nil {
		return fmt.Errorf("registering the namespaces: %w", err)
	}

	for _, ns := range resources.Namespaces() {
		if err := namespaces.Register(ctx, ns.Name, ns.Description); err != nil {
			return fmt.Errorf("registering the namespace %s: %w", ns.Name, err)
		}
	}

	definitions := registry.NewResourceRegistry(st)
	if err := definitions.RegisterDefault(ctx); err != nil {
		return fmt.Errorf("registering the resource types: %w", err)
	}

	for _, r := range resources.All() {
		if err := definitions.Register(ctx, r); err != nil {
			return fmt.Errorf("registering the resource type %s: %w", r.ResourceDefinition().Type, err)
		}
	}

	return nil
}

func nodeResources(name string, machineType machine.Type) []resource.Resource {
	nodename := k8s.NewNodename(k8s.NamespaceName, k8s.NodenameID)
	nodename.TypedSpec().Nodename = name

	hostname := network.NewHostnameStatus(network.NamespaceName, network.HostnameID)
	hostname.TypedSpec().Hostname = name

	typ := config.NewMachineType()
	typ.SetMachineType(machineType)

	status := runtimeres.NewMachineStatus()
	status.TypedSpec().Stage = runtimeres.MachineStageRunning
	status.TypedSpec().Status.Ready = true

	disk := block.NewSystemDisk(block.NamespaceName, block.SystemDiskID)
	disk.TypedSpec().DiskID = "vda"
	disk.TypedSpec().DevPath = "/dev/vda"

	link := network.NewLinkStatus(network.NamespaceName, linkName)
	link.TypedSpec().HardwareAddr = nethelpers.HardwareAddr(net.HardwareAddr{0x02, 0, 0, 0, 0, 1})
	link.TypedSpec().Type = nethelpers.LinkEther
	link.TypedSpec().LinkState = true
	link.TypedSpec().OperationalState = nethelpers.OperStateUp
	link.TypedSpec().MTU = 1500

	address := network.NewAddressStatus(network.NamespaceName, linkName+"/192.0.2.10/24")
	address.TypedSpec().Address = netip.MustParsePrefix("192.0.2.10/24")
	address.TypedSpec().LinkName = linkName
	address.TypedSpec().Family = nethelpers.FamilyInet4

	values := []resource.Resource{nodename, hostname, typ, status, disk, link, address}

	if machineType.IsControlPlane() {
		member := etcd.NewMember(etcd.NamespaceName, etcd.LocalMemberID)
		member.TypedSpec().MemberID = etcd.FormatMemberID(etcdMembers[0].id)
		values = append(values, member)
	}

	for _, other := range []string{controlPlaneName, workerName} {
		member := clusterres.NewMember(clusterres.NamespaceName, other)
		member.TypedSpec().Hostname = other
		member.TypedSpec().MachineType = machine.TypeWorker

		if other == controlPlaneName {
			member.TypedSpec().MachineType = machine.TypeControlPlane
		}

		values = append(values, member)
	}

	return values
}

// nodeCertificates returns the secrets of the node that nodeapi uses. A worker has fewer of them.
func nodeCertificates(name string, machineType machine.Type, c *cluster) ([]resource.Resource, error) {
	var err error

	api := secrets.NewAPI()
	api.TypedSpec().AcceptedCAs = c.pki.machine.accepted()

	if api.TypedSpec().Server, err = c.pki.machine.issue(name); err != nil {
		return nil, err
	}

	if !machineType.IsControlPlane() {
		return []resource.Resource{api}, nil
	}

	if api.TypedSpec().Client, err = c.pki.machine.issue(name, string(role.Impersonator)); err != nil {
		return nil, err
	}

	root := secrets.NewKubernetesRoot(secrets.KubernetesRootID)
	root.TypedSpec().IssuingCA = c.pki.kubernetes.pair()
	root.TypedSpec().AcceptedCAs = c.pki.kubernetes.accepted()
	root.TypedSpec().AggregatorCA = c.pki.aggregator.pair()

	kubernetes := secrets.NewKubernetes()
	kubernetes.TypedSpec().LocalhostAdminKubeconfig = c.adminKubeconfig

	etcdClient := etcd.NewClientSpec()
	etcdClient.TypedSpec().AcceptedCAs = c.pki.etcd.accepted()

	if etcdClient.TypedSpec().Certificate, err = c.pki.etcd.issue(name); err != nil {
		return nil, err
	}

	return []resource.Resource{api, root, kubernetes, etcdClient}, nil
}
