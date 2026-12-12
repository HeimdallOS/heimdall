// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package destructive

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"google.golang.org/grpc/codes"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/resources/block"
	"github.com/siderolabs/talos/pkg/machinery/resources/cluster"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
)

// FactsClient is the part of the node API the reset summary reads.
//
// Every method is called with a context which already targets one node.
type FactsClient interface {
	Version(ctx context.Context) (string, error)
	Hostname(ctx context.Context) (string, error)
	MachineType(ctx context.Context) (machine.Type, error)
	SystemDisk(ctx context.Context) (string, error)
	// LocalEtcdMemberID returns an empty ID without an error when the node is not an etcd member.
	LocalEtcdMemberID(ctx context.Context) (string, error)
	EtcdMembers(ctx context.Context) ([]EtcdMember, error)
	ClusterMembers(ctx context.Context) ([]string, error)
	// EtcdMemberHealth returns an error when the node of the etcd member does
	// not answer or its etcd member reports errors.
	EtcdMemberHealth(ctx context.Context, member EtcdMember) error
}

// FactsTimeout bounds how long talosctl waits for the facts of one node.
const FactsTimeout = 15 * time.Second

// MemberProbeTimeout bounds the health check of one etcd member.
const MemberProbeTimeout = 4 * time.Second

// CollectNodeFacts reads the facts of one node, recording what could not be read.
//
//nolint:gocyclo
func CollectNodeFacts(ctx context.Context, node string, c FactsClient) NodeFacts {
	ctx, cancel := context.WithTimeout(ctx, FactsTimeout)
	defer cancel()

	facts := NodeFacts{Node: safeout.Cell(node)}

	problem := func(what string, err error) {
		facts.Problems = append(facts.Problems, fmt.Sprintf("%s: %s", what, safeout.Cell(err.Error())))
	}

	version, err := c.Version(ctx)
	if err != nil {
		// the node API did not answer, so nothing else will either
		problem("could not reach the node API", err)

		return facts
	}

	facts.Version = safeout.Cell(version)

	if hostname, err := c.Hostname(ctx); err != nil {
		problem("hostname", err)
	} else {
		facts.Hostname = safeout.Cell(hostname)
	}

	if machineType, err := c.MachineType(ctx); err != nil {
		problem("machine type", err)
	} else {
		facts.MachineType = machineType
	}

	if disk, err := c.SystemDisk(ctx); err != nil {
		problem("system disk", err)
	} else {
		facts.SystemDisk = safeout.Cell(disk)
	}

	if facts.MachineType.IsControlPlane() || facts.MachineType == machine.TypeUnknown {
		if id, err := c.LocalEtcdMemberID(ctx); err != nil {
			problem("etcd member", err)
		} else {
			facts.EtcdMemberID = id
		}

		if members, err := c.EtcdMembers(ctx); err != nil {
			problem("etcd member list", err)
		} else {
			facts.EtcdMembers = make([]EtcdMember, 0, len(members))

			for _, m := range members {
				m.Hostname = safeout.Cell(m.Hostname)
				facts.EtcdMembers = append(facts.EtcdMembers, m)
			}
		}
	}

	if members, err := c.ClusterMembers(ctx); err != nil {
		problem("cluster members", err)
	} else {
		for _, m := range members {
			facts.ClusterMembers = append(facts.ClusterMembers, safeout.Cell(m))
		}
	}

	probeEtcdMembers(ctx, c, &facts)

	return facts
}

// probeEtcdMembers checks every other voting member of the list: a member whose
// node is gone stays registered in etcd, but it no longer counts for quorum.
func probeEtcdMembers(ctx context.Context, c FactsClient, facts *NodeFacts) {
	for i := range facts.EtcdMembers {
		m := &facts.EtcdMembers[i]

		if m.Learner || (facts.EtcdMemberID != "" && m.ID == facts.EtcdMemberID) {
			continue
		}

		probeCtx, cancel := context.WithTimeout(ctx, MemberProbeTimeout)
		err := c.EtcdMemberHealth(probeCtx, *m)

		cancel()

		if err != nil {
			m.Down = safeout.Cell(err.Error())
		}
	}
}

// APIFactsClient reads node facts through the node API.
type APIFactsClient struct {
	Client *client.Client
}

// Version implements FactsClient.
func (a APIFactsClient) Version(ctx context.Context) (string, error) {
	resp, err := a.Client.Version(ctx)
	if err != nil {
		return "", err
	}

	if len(resp.GetMessages()) == 0 {
		return "", errors.New("the node returned no version")
	}

	return resp.GetMessages()[0].GetVersion().GetTag(), nil
}

// Hostname implements FactsClient.
func (a APIFactsClient) Hostname(ctx context.Context) (string, error) {
	res, err := safe.StateGetByID[*network.HostnameStatus](ctx, a.Client.COSI, network.HostnameID)
	if err != nil {
		return "", err
	}

	return res.TypedSpec().Hostname, nil
}

// MachineType implements FactsClient.
func (a APIFactsClient) MachineType(ctx context.Context) (machine.Type, error) {
	res, err := safe.StateGetByID[*config.MachineType](ctx, a.Client.COSI, config.MachineTypeID)
	if err != nil {
		return machine.TypeUnknown, err
	}

	return res.MachineType(), nil
}

// SystemDisk implements FactsClient.
func (a APIFactsClient) SystemDisk(ctx context.Context) (string, error) {
	res, err := safe.StateGetByID[*block.SystemDisk](ctx, a.Client.COSI, block.SystemDiskID)
	if err != nil {
		return "", err
	}

	return res.TypedSpec().DevPath, nil
}

// LocalEtcdMemberID implements FactsClient.
func (a APIFactsClient) LocalEtcdMemberID(ctx context.Context) (string, error) {
	res, err := safe.StateGetByID[*etcd.Member](ctx, a.Client.COSI, etcd.LocalMemberID)
	if err != nil {
		if isNotFound(err) {
			return "", nil
		}

		return "", err
	}

	return res.TypedSpec().MemberID, nil
}

// EtcdMembers implements FactsClient.
func (a APIFactsClient) EtcdMembers(ctx context.Context) ([]EtcdMember, error) {
	resp, err := a.Client.EtcdMemberList(ctx, &machineapi.EtcdMemberListRequest{})
	if err != nil {
		return nil, err
	}

	if len(resp.GetMessages()) == 0 {
		return nil, errors.New("the node returned no etcd member list")
	}

	members := []EtcdMember{}

	for _, m := range resp.GetMessages()[0].GetMembers() {
		members = append(members, EtcdMember{
			ID:        etcd.FormatMemberID(m.GetId()),
			Hostname:  m.GetHostname(),
			Addr:      memberAddr(m.GetClientUrls()),
			ClientURL: FirstURL(m.GetClientUrls()),
			Learner:   m.GetIsLearner(),
		})
	}

	return members, nil
}

// memberAddr returns the host of the first etcd client URL, which is the address of the member's node.
func memberAddr(clientURLs []string) string {
	for _, raw := range clientURLs {
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			return u.Hostname()
		}
	}

	return ""
}

// FirstURL returns the first of the etcd client URLs, or an empty string.
func FirstURL(urls []string) string {
	if len(urls) == 0 {
		return ""
	}

	return urls[0]
}

// EtcdMemberHealth implements FactsClient: it asks the member's node, through
// the node API proxy, for the status of its etcd member.
func (a APIFactsClient) EtcdMemberHealth(ctx context.Context, member EtcdMember) error {
	if member.Addr == "" {
		return errors.New("the member has no client URL")
	}

	resp, err := a.Client.EtcdStatus(client.WithNode(ctx, member.Addr))
	if err != nil {
		return err
	}

	for _, msg := range resp.GetMessages() {
		if errs := msg.GetMemberStatus().GetErrors(); len(errs) > 0 {
			return errors.New(strings.Join(errs, "; "))
		}
	}

	return nil
}

// ClusterMembers implements FactsClient.
func (a APIFactsClient) ClusterMembers(ctx context.Context) ([]string, error) {
	items, err := safe.StateListAll[*cluster.Member](ctx, a.Client.COSI)
	if err != nil {
		return nil, err
	}

	var hostnames []string

	for res := range items.All() {
		hostnames = append(hostnames, res.TypedSpec().Hostname)
	}

	return hostnames, nil
}

func isNotFound(err error) bool {
	return state.IsNotFoundError(err) || client.StatusCode(err) == codes.NotFound
}
