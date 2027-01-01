// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package services

import (
	"context"
	"path/filepath"

	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/events"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/health"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/process"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/restart"
	"github.com/siderolabs/talos/internal/pkg/capability"
	"github.com/siderolabs/talos/internal/pkg/selinux/selabel"
	"github.com/siderolabs/talos/pkg/conditions"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// registryD serves the image cache to containerd.
//
// It runs as a process of its own, started from the init binary like metricsd, with a user of its own
// and without capabilities.
type registryD struct{}

// NewRegistryD returns a new docker mirror registry service.
func NewRegistryD() system.Service                                       { return &registryD{} }
func (r *registryD) ID(runtime.Runtime) string                           { return constants.RegistrydServiceID }
func (r *registryD) HealthSettings(runtime.Runtime) *health.Settings     { return &health.DefaultSettings }
func (r *registryD) PreFunc(context.Context, runtime.Runtime) error      { return nil }
func (r *registryD) PostFunc(runtime.Runtime, events.ServiceState) error { return nil }
func (r *registryD) Condition(runtime.Runtime) conditions.Condition      { return nil }
func (r *registryD) DependsOn(runtime.Runtime) []string                  { return nil }
func (r *registryD) Volumes(runtime.Runtime) []string                    { return nil }

func (r *registryD) HealthFunc(runtime.Runtime) health.Check {
	return func(ctx context.Context) error {
		return simpleHealthCheck(ctx, "http://"+constants.RegistrydListenAddress+"/healthz")
	}
}

func (r *registryD) Runner(rt runtime.Runtime) (runner.Runner, error) {
	return restart.New(
		process.NewRunner(
			false, &runner.Args{
				ID: constants.RegistrydServiceID,
				ProcessArgs: []string{
					"/usr/bin/" + constants.RegistrydServiceID,
					// the disk is faster than the ISO
					"--root=" + constants.ImageCacheDiskMountPoint,
					"--root=" + filepath.Join(constants.ImageCacheISOMountPoint, constants.ImageCacheISODirectory),
				},
			},
			runner.WithLoggingManager(rt.Logging()),
			runner.WithEnv([]string{constants.EnvRegistrydGomemlimit()}),
			runner.WithOOMScoreAdj(-500),
			runner.WithDroppedCapabilities(capability.AllCapabilitiesSetLowercase()),
			runner.WithUID(constants.RegistrydUserID),
			runner.WithGID(constants.RegistrydUserID),
			runner.WithSelinuxLabel(selabel.Registryd()),
			runner.WithCgroupPath(constants.CgroupRegistryd),
		),
		restart.WithType(restart.Forever),
	), nil
}

// APIRestartAllowed implements APIRestartableService.
//
// A restart loses nothing, because registryd only reads the image cache.
func (r *registryD) APIRestartAllowed(runtime.Runtime) bool {
	return true
}
