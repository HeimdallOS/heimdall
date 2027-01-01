// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kubernetes

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	gokubernetes "github.com/siderolabs/go-kubernetes/kubernetes"
	"github.com/siderolabs/go-kubernetes/kubernetes/upgrade"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
	"k8s.io/client-go/rest"

	"github.com/siderolabs/talos/pkg/kubernetes"
	"github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

const defaultManifest = "11-core-dns"

// nodeState is the state of a node which needs some manifests and has others.
func nodeState(t *testing.T, listed []k8s.ExtraManifest, present ...string) state.State {
	t.Helper()

	st := state.WrapCore(inmem.NewState())

	config := k8s.NewExtraManifestsConfig()
	config.TypedSpec().ExtraManifests = listed
	require.NoError(t, st.Create(t.Context(), config))

	for _, id := range present {
		owner := "k8s.ExtraManifestController"
		if id == defaultManifest {
			owner = k8s.DefaultManifestsOwner
		}

		require.NoError(t, st.Create(t.Context(), k8s.NewManifest(k8s.ControlPlaneNamespaceName, id), state.WithCreateOwner(owner)))
	}

	return st
}

func TestCheckPrune(t *testing.T) {
	cloud := k8s.ExtraManifest{Priority: "30", Name: "https://example.org/cloud.yaml", URL: "https://user:secret@example.org/cloud.yaml"}
	extra := k8s.ExtraManifest{Priority: "99", Name: "https://example.org/extra.yaml", URL: "https://example.org/extra.yaml"}
	inline := k8s.ExtraManifest{Priority: "99", Name: "inline", InlineManifest: "kind: ConfigMap"}
	empty := k8s.ExtraManifest{Priority: "99", Name: "empty"}
	named := k8s.ExtraManifest{Priority: "99", Name: "inline", URL: "https://example.org/inline.yaml"}
	// nodes before v1.15.0-heimdall.4 use the URL as the name
	oldNode := k8s.ExtraManifest{Priority: "30", Name: cloud.URL, URL: cloud.URL}

	for _, tc := range []struct {
		name     string
		listed   []k8s.ExtraManifest
		present  []string
		expected []string
	}{
		{"no extra manifests", nil, []string{defaultManifest}, nil},
		{"all are there", []k8s.ExtraManifest{cloud, extra, inline}, []string{defaultManifest, "30-" + cloud.Name, "99-" + extra.Name, "99-inline"}, nil},
		{"an inline manifest without contents", []k8s.ExtraManifest{empty}, []string{defaultManifest}, nil},
		{"the same manifest twice", []k8s.ExtraManifest{extra, extra}, []string{defaultManifest, "99-" + extra.Name}, nil},
		{"some were not downloaded", []k8s.ExtraManifest{cloud, extra, inline}, []string{defaultManifest, "99-inline"}, []string{cloud.Name, extra.Name}},
		{"the ID of another group", []k8s.ExtraManifest{extra}, []string{defaultManifest, "30-" + extra.Name}, []string{extra.Name}},
		{"a name with credentials", []k8s.ExtraManifest{oldNode}, []string{defaultManifest}, []string{"@example.org/cloud.yaml"}},
		{"two manifests with one ID", []k8s.ExtraManifest{named, inline}, []string{defaultManifest, "99-inline"}, []string{`two manifests have the name "inline"`}},
		{"the node has just started", nil, nil, []string{"default manifests"}},
		{"only the extra manifests are there", []k8s.ExtraManifest{inline}, []string{"99-inline"}, []string{"default manifests"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkPrune(client.WithNode(t.Context(), "10.5.0.2"), nodeState(t, tc.listed, tc.present...), true, UpgradeOptions{})
			if tc.expected == nil {
				require.NoError(t, err)

				return
			}

			for _, expected := range tc.expected {
				require.ErrorContains(t, err, expected)
			}

			require.ErrorContains(t, err, `node "10.5.0.2"`)
			require.ErrorContains(t, err, "--manifests-no-prune")
			require.NotContains(t, err.Error(), "secret")
		})
	}
}

func TestCheckPruneWithoutConfiguration(t *testing.T) {
	err := checkPrune(t.Context(), state.WrapCore(inmem.NewState()), true, UpgradeOptions{})

	require.ErrorContains(t, err, "which manifests the node needs")
}

type fakeMachine struct{ machine.MachineServiceClient }

func (fakeMachine) Version(context.Context, *emptypb.Empty, ...grpc.CallOption) (*machine.VersionResponse, error) {
	return &machine.VersionResponse{Messages: []*machine.Version{{Version: &machine.VersionInfo{Tag: "v1.15.0"}}}}, nil
}

func fakeClient(st state.State) *client.Client {
	return &client.Client{MachineClient: fakeMachine{}, COSI: st} //nolint:staticcheck // there is no other way to set them
}

var errSyncStarted = errors.New("the sync has started")

// fakeCluster has one control plane node. The sync gets errSyncStarted as soon as it connects to Kubernetes.
type fakeCluster struct {
	UpgradeProvider

	client     *client.Client
	kubernetes *rest.Config
}

func (cluster *fakeCluster) Client(...string) (*client.Client, error) { return cluster.client, nil }

func (cluster *fakeCluster) Close() error { return nil }

func (cluster *fakeCluster) K8sHelper(context.Context) (*kubernetes.Client, error) {
	helper, err := gokubernetes.NewForConfig(cluster.kubernetes)

	return &kubernetes.Client{Client: helper}, err
}

func (cluster *fakeCluster) K8sRestConfig(context.Context) (*rest.Config, error) {
	if cluster.kubernetes == nil {
		return nil, errSyncStarted
	}

	return cluster.kubernetes, nil
}

func TestManifestsSyncStopsBeforePrune(t *testing.T) {
	const missing = "the default manifests"

	for _, tc := range []struct {
		name     string
		useSSA   bool
		options  UpgradeOptions
		stops    bool
		warnings int
	}{
		{name: "it would delete objects", useSSA: true, stops: true},
		{name: "it keeps all objects", useSSA: true, options: UpgradeOptions{NoPrune: true}},
		{name: "a dry run", useSSA: true, options: UpgradeOptions{DryRun: true}, warnings: 1},
		{name: "the old sync never deletes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log strings.Builder

			tc.options.LogOutput = &log

			err := PerformManifestsSync(t.Context(), &fakeCluster{client: fakeClient(nodeState(t, nil))}, tc.useSSA, tc.options)

			if tc.stops {
				require.ErrorContains(t, err, missing)
			} else {
				require.ErrorIs(t, err, errSyncStarted)
			}

			require.Equal(t, tc.warnings, strings.Count(log.String(), missing))
		})
	}
}

// The images of the control plane must not be changed if the sync at the end is going to refuse its work.
func TestUpgradeChecksManifestsFirst(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		//nolint:errcheck
		io.WriteString(w, `{"kind": "NodeList", "apiVersion": "v1", "items": [{
			"metadata": {"name": "cp-1", "labels": {"node-role.kubernetes.io/control-plane": ""}},
			"status": {"addresses": [{"type": "InternalIP", "address": "10.5.0.2"}]}
		}]}`)
	}))
	defer server.Close()

	path, err := upgrade.NewPath("1.37.0", "1.37.1")
	require.NoError(t, err)

	err = Upgrade(
		t.Context(),
		&fakeCluster{client: fakeClient(nodeState(t, nil)), kubernetes: &rest.Config{Host: server.URL}},
		UpgradeOptions{
			Path:                   path,
			KubeletImage:           "kubelet",
			APIServerImage:         "kube-apiserver",
			ControllerManagerImage: "kube-controller-manager",
			SchedulerImage:         "kube-scheduler",
			ProxyImage:             "kube-proxy",
			LogOutput:              io.Discard,
		},
	)

	require.ErrorContains(t, err, `node "10.5.0.2"`)
	require.ErrorContains(t, err, "default manifests")
}
