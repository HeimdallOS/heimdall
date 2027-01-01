// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s_test

import (
	"fmt"
	"testing"

	"github.com/siderolabs/gen/xslices"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"

	"github.com/siderolabs/talos/internal/app/machined/pkg/controllers/ctest"
	k8sctrl "github.com/siderolabs/talos/internal/app/machined/pkg/controllers/k8s"
	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

type ManifestOrderSuite struct {
	ctest.DefaultSuite
}

const manifestOrderMachine = `version: v1alpha1
machine:
  type: %s
cluster:
  controlPlane:
    endpoint: https://foo:6443
  externalCloudProvider:
    enabled: true
    manifests: [https://example.com/ccm.yaml]
  extraManifests: [https://example.com/extra.yaml]
  inlineManifests:
    - name: legacy
      contents: "kind: A"
---
apiVersion: v1alpha1
kind: KubeInlineManifestConfig
name: crds
manifest: "kind: CustomResourceDefinition"
---
apiVersion: v1alpha1
kind: KubeExternalManifestConfig
name: operator
url: https://example.com/operator.yaml
`

func (suite *ManifestOrderSuite) machineConfig(machineType, order string) *config.MachineConfig {
	source := manifestOrderMachine
	if order != "" {
		source += "---\napiVersion: v1alpha1\nkind: KubeManifestOrderConfig\nmanifests: " + order + "\n"
	}

	provider, err := configloader.NewFromBytes([]byte(fmt.Sprintf(source, machineType)))
	suite.Require().NoError(err)

	return config.NewMachineConfig(provider)
}

func (suite *ManifestOrderSuite) replaceMachineConfig(cfg *config.MachineConfig) {
	current, err := suite.State().Get(suite.Ctx(), cfg.Metadata())
	suite.Require().NoError(err)

	cfg.Metadata().SetVersion(current.Metadata().Version())
	suite.Update(cfg)
}

func (suite *ManifestOrderSuite) assertOrder(expected []string) {
	ctest.AssertResource(suite, k8s.ManifestOrderID, func(order *k8s.ManifestOrder, asrt *assert.Assertions) {
		asrt.Equal(expected, order.TypedSpec().Manifests)
	})
}

func (suite *ManifestOrderSuite) TestWithoutTheDocumentNothingIsOrdered() {
	suite.Create(suite.machineConfig("controlplane", ""))

	suite.assertOrder(nil)
}

func (suite *ManifestOrderSuite) TestListedManifestsKeepTheOrderOfTheList() {
	suite.Create(suite.machineConfig("controlplane", "[operator, legacy, crds]"))

	suite.assertOrder([]string{"99-operator", "99-legacy", "99-crds"})

	// the IDs are the ones of the Manifest resources, which ExtraManifestController names after ExtraManifestsConfig
	ctest.AssertResource(suite, k8s.ExtraManifestsConfigID, func(cfg *k8s.ExtraManifestsConfig, asrt *assert.Assertions) {
		asrt.Subset(xslices.Map(cfg.TypedSpec().ExtraManifests, k8s.ExtraManifest.ManifestID), []string{"99-operator", "99-legacy", "99-crds"})
	})
}

func (suite *ManifestOrderSuite) TestAChangedListChangesTheOrder() {
	suite.Create(suite.machineConfig("controlplane", "[crds, operator]"))
	suite.assertOrder([]string{"99-crds", "99-operator"})

	suite.replaceMachineConfig(suite.machineConfig("controlplane", "[operator]"))
	suite.assertOrder([]string{"99-operator"})

	suite.replaceMachineConfig(suite.machineConfig("controlplane", ""))
	suite.assertOrder(nil)
}

func (suite *ManifestOrderSuite) TestTheOrderDoesNotChangeTheManifests() {
	suite.Create(suite.machineConfig("controlplane", ""))

	var unordered []k8s.ExtraManifest

	ctest.AssertResource(suite, k8s.ExtraManifestsConfigID, func(cfg *k8s.ExtraManifestsConfig, asrt *assert.Assertions) {
		unordered = cfg.TypedSpec().ExtraManifests
		asrt.Len(unordered, 5)
	})

	suite.replaceMachineConfig(suite.machineConfig("controlplane", "[operator, crds]"))
	suite.assertOrder([]string{"99-operator", "99-crds"})

	ctest.AssertResource(suite, k8s.ExtraManifestsConfigID, func(cfg *k8s.ExtraManifestsConfig, asrt *assert.Assertions) {
		asrt.Equal(unordered, cfg.TypedSpec().ExtraManifests)
	})
}

func (suite *ManifestOrderSuite) TestWorkersHaveNoOrder() {
	suite.Create(suite.machineConfig("worker", "[crds]"))

	ctest.AssertNoResource[*k8s.ManifestOrder](suite, k8s.ManifestOrderID)
}

func (suite *ManifestOrderSuite) TestTheOrderGoesAwayWithTheMachineConfig() {
	cfg := suite.machineConfig("controlplane", "[crds]")
	suite.Create(cfg)
	suite.assertOrder([]string{"99-crds"})

	suite.Destroy(cfg)
	ctest.AssertNoResource[*k8s.ManifestOrder](suite, k8s.ManifestOrderID)
}

func TestManifestOrderSuite(t *testing.T) {
	t.Parallel()

	suite.Run(t, &ManifestOrderSuite{
		DefaultSuite: ctest.DefaultSuite{
			AfterSetup: func(suite *ctest.DefaultSuite) {
				suite.Require().NoError(suite.Runtime().RegisterController(k8sctrl.NewManifestOrderController()))
				suite.Require().NoError(suite.Runtime().RegisterController(k8sctrl.NewControlPlaneExtraManifestsController()))
			},
		},
	})
}
