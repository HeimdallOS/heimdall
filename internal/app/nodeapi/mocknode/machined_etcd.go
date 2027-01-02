// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

// etcdVersion is the version of the etcd cluster that the mock of machined reports.
const etcdVersion = "3.7"

// EtcdMemberList implements the machine API.
func (m *machined) EtcdMemberList(context.Context, *machineapi.EtcdMemberListRequest) (*machineapi.EtcdMemberListResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return &machineapi.EtcdMemberListResponse{Messages: []*machineapi.EtcdMembers{{Members: slices.Clone(m.members)}}}, nil
}

// EtcdRemoveMemberByID implements the machine API.
func (m *machined) EtcdRemoveMemberByID(_ context.Context, req *machineapi.EtcdRemoveMemberByIDRequest) (*machineapi.EtcdRemoveMemberByIDResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	i := slices.IndexFunc(m.members, func(member *machineapi.EtcdMember) bool { return member.GetId() == req.GetMemberId() })
	if i < 0 {
		return nil, status.Error(codes.NotFound, "etcdserver: member not found")
	}

	m.members = slices.Delete(m.members, i, i+1)

	return &machineapi.EtcdRemoveMemberByIDResponse{}, nil
}

// EtcdForfeitLeadership implements the machine API.
func (m *machined) EtcdForfeitLeadership(context.Context, *machineapi.EtcdForfeitLeadershipRequest) (*machineapi.EtcdForfeitLeadershipResponse, error) {
	return &machineapi.EtcdForfeitLeadershipResponse{Messages: []*machineapi.EtcdForfeitLeadership{{Member: etcdMembers[1].name}}}, nil
}

// EtcdAlarmDisarm implements the machine API.
func (m *machined) EtcdAlarmDisarm(context.Context, *emptypb.Empty) (*machineapi.EtcdAlarmDisarmResponse, error) {
	return &machineapi.EtcdAlarmDisarmResponse{Messages: []*machineapi.EtcdAlarmDisarm{{
		MemberAlarms: []*machineapi.EtcdMemberAlarm{{MemberId: etcdMembers[0].id, Alarm: machineapi.EtcdMemberAlarm_NOSPACE}},
	}}}, nil
}

// EtcdDefragment implements the machine API.
func (m *machined) EtcdDefragment(context.Context, *emptypb.Empty) (*machineapi.EtcdDefragmentResponse, error) {
	return &machineapi.EtcdDefragmentResponse{Messages: []*machineapi.EtcdDefragment{{}}}, nil
}

// EtcdDowngradeValidate implements the machine API.
func (m *machined) EtcdDowngradeValidate(context.Context, *machineapi.EtcdDowngradeValidateRequest) (*machineapi.EtcdDowngradeValidateResponse, error) {
	return &machineapi.EtcdDowngradeValidateResponse{Messages: []*machineapi.EtcdDowngradeValidate{{ClusterDowngrade: clusterDowngrade()}}}, nil
}

// EtcdDowngradeEnable implements the machine API.
func (m *machined) EtcdDowngradeEnable(context.Context, *machineapi.EtcdDowngradeEnableRequest) (*machineapi.EtcdDowngradeEnableResponse, error) {
	return &machineapi.EtcdDowngradeEnableResponse{Messages: []*machineapi.EtcdDowngradeEnable{{ClusterDowngrade: clusterDowngrade()}}}, nil
}

// EtcdDowngradeCancel implements the machine API.
func (m *machined) EtcdDowngradeCancel(context.Context, *emptypb.Empty) (*machineapi.EtcdDowngradeCancelResponse, error) {
	return &machineapi.EtcdDowngradeCancelResponse{Messages: []*machineapi.EtcdDowngradeCancel{{ClusterDowngrade: clusterDowngrade()}}}, nil
}

func clusterDowngrade() *machineapi.EtcdClusterDowngrade {
	return &machineapi.EtcdClusterDowngrade{ClusterVersion: etcdVersion}
}
