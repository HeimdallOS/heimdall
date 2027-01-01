// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime_test

import (
	"testing"
	"time"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/resource/rtestutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"

	"github.com/siderolabs/talos/internal/app/machined/pkg/controllers/ctest"
	runtimectrls "github.com/siderolabs/talos/internal/app/machined/pkg/controllers/runtime"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	"github.com/siderolabs/talos/pkg/machinery/config/types/v1alpha1"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/runtime"
)

// TelemetryConfigSuite tests TelemetryConfigController.
type TelemetryConfigSuite struct {
	ctest.DefaultSuite
}

// TestTelemetryConfigSuite is the entry point for the test suite.
func TestTelemetryConfigSuite(t *testing.T) {
	suite.Run(t, new(TelemetryConfigSuite))
}

// TestTelemetryConfigNone verifies no resource is created when no machine config exists.
func (suite *TelemetryConfigSuite) TestTelemetryConfigNone() {
	suite.Require().NoError(suite.Runtime().RegisterController(&runtimectrls.TelemetryConfigController{}))

	rtestutils.AssertNoResource[*runtime.TelemetryConfig](suite.Ctx(), suite.T(), suite.State(), runtime.TelemetryConfigID)
}

// TestTelemetryConfigMachineConfigNoTelemetry verifies no resource is created when telemetry is not configured.
func (suite *TelemetryConfigSuite) TestTelemetryConfigMachineConfigNoTelemetry() {
	suite.Require().NoError(suite.Runtime().RegisterController(&runtimectrls.TelemetryConfigController{}))

	cfg := config.NewMachineConfig(
		container.NewV1Alpha1(
			&v1alpha1.Config{
				ConfigVersion: "v1alpha1",
				MachineConfig: &v1alpha1.MachineConfig{},
				ClusterConfig: &v1alpha1.ClusterConfig{},
			},
		),
	)
	suite.Require().NoError(suite.State().Create(suite.Ctx(), cfg))

	rtestutils.AssertNoResource[*runtime.TelemetryConfig](suite.Ctx(), suite.T(), suite.State(), runtime.TelemetryConfigID)
}

// TestTelemetryConfigMachineConfigWithTelemetry verifies resource is created when telemetry is configured.
func (suite *TelemetryConfigSuite) TestTelemetryConfigMachineConfigWithTelemetry() {
	suite.Require().NoError(suite.Runtime().RegisterController(&runtimectrls.TelemetryConfigController{}))

	cfg := config.NewMachineConfig(
		container.NewV1Alpha1(
			&v1alpha1.Config{
				ConfigVersion: "v1alpha1",
				MachineConfig: &v1alpha1.MachineConfig{
					MachineTelemetry: &v1alpha1.TelemetryConfig{
						TelemetryEndpoint: "otelcol.example.com:4317",
						TelemetryInsecure: true,
						TelemetryResourceAttributes: map[string]string{
							"deployment.environment": "test",
						},
					},
				},
				ClusterConfig: &v1alpha1.ClusterConfig{},
			},
		),
	)
	suite.Require().NoError(suite.State().Create(suite.Ctx(), cfg))

	rtestutils.AssertResources[*runtime.TelemetryConfig](
		suite.Ctx(), suite.T(), suite.State(),
		[]resource.ID{runtime.TelemetryConfigID},
		func(res *runtime.TelemetryConfig, asrt *assert.Assertions) {
			asrt.Equal("otelcol.example.com:4317", res.TypedSpec().Endpoint)
			asrt.True(res.TypedSpec().Insecure)
			asrt.Equal(30*time.Second, res.TypedSpec().Interval) // default
			asrt.Equal(map[string]string{"deployment.environment": "test"}, res.TypedSpec().ResourceAttributes)
		},
	)
}

// TestTelemetryConfigCustomInterval verifies custom interval is set correctly.
func (suite *TelemetryConfigSuite) TestTelemetryConfigCustomInterval() {
	suite.Require().NoError(suite.Runtime().RegisterController(&runtimectrls.TelemetryConfigController{}))

	cfg := config.NewMachineConfig(
		container.NewV1Alpha1(
			&v1alpha1.Config{
				ConfigVersion: "v1alpha1",
				MachineConfig: &v1alpha1.MachineConfig{
					MachineTelemetry: &v1alpha1.TelemetryConfig{
						TelemetryEndpoint: "collector:4317",
						TelemetryInterval: 60 * time.Second,
					},
				},
				ClusterConfig: &v1alpha1.ClusterConfig{},
			},
		),
	)
	suite.Require().NoError(suite.State().Create(suite.Ctx(), cfg))

	rtestutils.AssertResources[*runtime.TelemetryConfig](
		suite.Ctx(), suite.T(), suite.State(),
		[]resource.ID{runtime.TelemetryConfigID},
		func(res *runtime.TelemetryConfig, asrt *assert.Assertions) {
			asrt.Equal("collector:4317", res.TypedSpec().Endpoint)
			asrt.Equal(60*time.Second, res.TypedSpec().Interval)
		},
	)
}

// TestTelemetryConfigResourceCleanup verifies resource is destroyed when telemetry endpoint is cleared.
func (suite *TelemetryConfigSuite) TestTelemetryConfigResourceCleanup() {
	suite.Require().NoError(suite.Runtime().RegisterController(&runtimectrls.TelemetryConfigController{}))

	cfg := config.NewMachineConfig(
		container.NewV1Alpha1(
			&v1alpha1.Config{
				ConfigVersion: "v1alpha1",
				MachineConfig: &v1alpha1.MachineConfig{
					MachineTelemetry: &v1alpha1.TelemetryConfig{
						TelemetryEndpoint: "collector:4317",
					},
				},
				ClusterConfig: &v1alpha1.ClusterConfig{},
			},
		),
	)
	suite.Require().NoError(suite.State().Create(suite.Ctx(), cfg))

	rtestutils.AssertResources[*runtime.TelemetryConfig](
		suite.Ctx(), suite.T(), suite.State(),
		[]resource.ID{runtime.TelemetryConfigID},
		func(res *runtime.TelemetryConfig, asrt *assert.Assertions) {
			asrt.Equal("collector:4317", res.TypedSpec().Endpoint)
		},
	)

	// Update config to remove telemetry endpoint.
	ctest.UpdateWithConflicts(suite, cfg, func(r *config.MachineConfig) error {
		r.Container().RawV1Alpha1().MachineConfig.MachineTelemetry = nil

		return nil
	})

	rtestutils.AssertNoResource[*runtime.TelemetryConfig](suite.Ctx(), suite.T(), suite.State(), runtime.TelemetryConfigID)
}
