// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cluster_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/siderolabs/go-retry/retry"
	"github.com/stretchr/testify/suite"

	clusterctrl "github.com/siderolabs/talos/internal/app/machined/pkg/controllers/cluster"
	"github.com/siderolabs/talos/internal/app/machined/pkg/controllers/ctest"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/services"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/types/v1alpha1"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/cluster"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

// fakeDiscoverydServices records what the controller does with the discoveryd service.
type fakeDiscoverydServices struct {
	mu      sync.Mutex
	loaded  *services.Discoveryd
	running bool
	starts  int
}

func (f *fakeDiscoverydServices) IsRunning(id string) (system.Service, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.loaded == nil || id != constants.DiscoverydServiceID {
		return nil, false, fmt.Errorf("service %q not defined", id)
	}

	return f.loaded, f.running, nil
}

func (f *fakeDiscoverydServices) Load(svcs ...system.Service) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.loaded == nil {
		f.loaded = svcs[0].(*services.Discoveryd) //nolint:forcetypeassert
	}

	return []string{constants.DiscoverydServiceID}
}

func (f *fakeDiscoverydServices) Start(...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.running = true
	f.starts++

	return nil
}

func (f *fakeDiscoverydServices) Unload(context.Context, ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.loaded = nil
	f.running = false

	return nil
}

// state returns the cluster ID of the running service ("" if it does not run) and the number of starts.
func (f *fakeDiscoverydServices) state() (string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.loaded == nil || !f.running {
		return "", f.starts
	}

	return f.loaded.ClusterID, f.starts
}

type DiscoverydSuite struct {
	ctest.DefaultSuite

	services    *fakeDiscoverydServices
	runtimePath string
}

func (suite *DiscoverydSuite) createMachineConfig(clusterEndpoint string) {
	cfg := config.NewMachineConfig(container.NewV1Alpha1(&v1alpha1.Config{
		ConfigVersion: "v1alpha1",
		ClusterConfig: &v1alpha1.ClusterConfig{
			ControlPlane: &v1alpha1.ControlPlaneConfig{ //nolint:staticcheck // testing deprecated field
				Endpoint: &v1alpha1.Endpoint{
					URL: must(url.Parse(clusterEndpoint)),
				},
			},
		},
	}))

	suite.Create(cfg)
}

func (suite *DiscoverydSuite) createDiscoveryConfig(endpoint, clusterID string) *cluster.Config {
	cfg := cluster.NewConfig(config.NamespaceName, cluster.ConfigID)
	cfg.TypedSpec().ServiceEndpoints = []cluster.ServiceEndpoint{{Name: "default", Endpoint: endpoint}}
	cfg.TypedSpec().ServiceClusterID = clusterID

	suite.Create(cfg)

	return cfg
}

func (suite *DiscoverydSuite) createMachineType(typ machine.Type) {
	machineType := config.NewMachineType()
	machineType.SetMachineType(typ)

	suite.Create(machineType)
}

func (suite *DiscoverydSuite) createCertificate(crt, key string) *secrets.DiscoveryService {
	res := secrets.NewDiscoveryService()
	res.TypedSpec().Server = &x509.PEMEncodedCertificateAndKey{Crt: []byte(crt), Key: []byte(key)}

	suite.Create(res)

	return res
}

func (suite *DiscoverydSuite) assertRunning(clusterID string) {
	suite.AssertWithin(5*time.Second, 50*time.Millisecond, func() error {
		if running, _ := suite.services.state(); running != clusterID {
			return retry.ExpectedErrorf("discoveryd runs for cluster %q, expected %q", running, clusterID)
		}

		return nil
	})
}

func (suite *DiscoverydSuite) assertFile(name, contents string) {
	suite.AssertWithin(5*time.Second, 50*time.Millisecond, func() error {
		data, err := os.ReadFile(filepath.Join(suite.runtimePath, name))
		if err != nil {
			return retry.ExpectedError(err)
		}

		if string(data) != contents {
			return retry.ExpectedErrorf("%s holds %q, expected %q", name, data, contents)
		}

		return nil
	})
}

func (suite *DiscoverydSuite) TestControlPlaneWithInClusterEndpoint() {
	suite.createMachineType(machine.TypeControlPlane)
	suite.createMachineConfig("https://10.5.0.1:6443")
	discoveryConfig := suite.createDiscoveryConfig("10.5.0.1:3000", "cluster-1")
	certificate := suite.createCertificate("crt-1", "key-1")

	suite.assertRunning("cluster-1")
	suite.assertFile(constants.DiscoverydCertFilename, "crt-1")
	suite.assertFile(constants.DiscoverydKeyFilename, "key-1")

	// a renewed certificate is written without a restart
	certificate.TypedSpec().Server = &x509.PEMEncodedCertificateAndKey{Crt: []byte("crt-2"), Key: []byte("key-2")}
	suite.Update(certificate)

	suite.assertFile(constants.DiscoverydCertFilename, "crt-2")
	suite.assertFile(constants.DiscoverydKeyFilename, "key-2")

	_, starts := suite.services.state()
	suite.Assert().Equal(1, starts)

	// a new cluster ID restarts the service
	discoveryConfig.TypedSpec().ServiceClusterID = "cluster-2"
	suite.Update(discoveryConfig)

	suite.assertRunning("cluster-2")

	// pointing the nodes elsewhere stops the service and removes the key
	discoveryConfig.TypedSpec().ServiceEndpoints = []cluster.ServiceEndpoint{{Name: "default", Endpoint: "discovery.example.com:443"}}
	suite.Update(discoveryConfig)

	suite.assertRunning("")

	suite.AssertWithin(5*time.Second, 50*time.Millisecond, func() error {
		if _, err := os.Stat(suite.runtimePath); !os.IsNotExist(err) {
			return retry.ExpectedErrorf("%s still exists: %v", suite.runtimePath, err)
		}

		return nil
	})
}

func (suite *DiscoverydSuite) TestWorker() {
	suite.createMachineType(machine.TypeWorker)
	suite.createMachineConfig("https://10.5.0.1:6443")
	suite.createDiscoveryConfig("10.5.0.1:3000", "cluster-1")
	suite.createCertificate("crt-1", "key-1")

	// give the controller time to act on all inputs
	time.Sleep(500 * time.Millisecond)

	running, starts := suite.services.state()
	suite.Assert().Empty(running)
	suite.Assert().Zero(starts)
	suite.Assert().NoDirExists(suite.runtimePath)
}

func TestDiscoverydSuite(t *testing.T) {
	t.Parallel()

	keepOwner := -1

	s := &DiscoverydSuite{}

	s.DefaultSuite = ctest.DefaultSuite{
		Timeout: 10 * time.Second,
		AfterSetup: func(suite *ctest.DefaultSuite) {
			s.services = &fakeDiscoverydServices{}
			s.runtimePath = filepath.Join(suite.T().TempDir(), "discoveryd")

			suite.Require().NoError(suite.Runtime().RegisterController(&clusterctrl.DiscoverydController{
				V1Alpha1Services: s.services,
				RuntimePath:      s.runtimePath,
				FileOwner:        &keepOwner,
			}))
		},
	}

	suite.Run(t, s)
}
