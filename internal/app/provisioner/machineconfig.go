// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provisioner

import (
	"context"
	"fmt"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/config/generate"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/types/network"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

const (
	// userDataKey is the key KubeVirt takes the user data of a NoCloud disk from.
	userDataKey = "userdata"
	// installDisk is the first virtio disk of the virtual machine, which the chart puts first.
	installDisk = "/dev/vda"
)

// configSecret names the Secret with the configuration of a machine.
func configSecret(machineName string) string { return machineName + "-config" }

// writeMachineConfigs writes the configuration of every machine. A machine reads it when it starts
// with an empty disk, so a change reaches a machine that is installed only when it is replaced.
func (p *Provisioner) writeMachineConfigs(ctx context.Context, bundle *secrets.Bundle, reach addresses) error {
	input, err := p.configInput(bundle, reach)
	if err != nil {
		return err
	}

	for _, t := range []machine.Type{machine.TypeControlPlane, machine.TypeWorker} {
		for _, name := range p.machineNames(t) {
			encoded, err := machineConfig(input, t, name)
			if err != nil {
				return fmt.Errorf("generating the configuration of %s: %w", name, err)
			}

			if err := p.putConfig(ctx, configSecret(name), map[string][]byte{userDataKey: encoded}); err != nil {
				return err
			}
		}
	}

	return nil
}

func (p *Provisioner) configInput(bundle *secrets.Bundle, reach addresses) (*generate.Input, error) {
	names := []string{p.Name, p.Name + "." + p.Namespace, p.serviceName(), p.nodeAPIName(), reach.service, "127.0.0.1"}
	if reach.host != "" {
		names = append(names, reach.host)
	}

	input, err := generate.NewInput(p.Name, kubernetesURL(reach.service), constants.DefaultKubernetesVersion,
		generate.WithSecretsBundle(bundle),
		generate.WithInstallDisk(installDisk),
		generate.WithInstallImage(p.InstallerImage),
		generate.WithAllowSchedulingOnControlPlanes(true),
		generate.WithAdditionalSubjectAltNames(names),
	)
	if err != nil {
		return nil, fmt.Errorf("preparing the machine configuration: %w", err)
	}

	input.PodNet = []string{p.PodSubnet}
	input.ServiceNet = []string{p.ServiceSubnet}

	return input, nil
}

func machineConfig(input *generate.Input, t machine.Type, name string) ([]byte, error) {
	generated, err := input.Config(t)
	if err != nil {
		return nil, fmt.Errorf("generating: %w", err)
	}

	documents := make([]config.Document, 0, len(generated.Documents()))

	for _, document := range generated.Documents() {
		// The generated hostname is derived from the identity of the machine and changes when it
		// is replaced; etcd and Kubernetes recognize a machine that comes back by its name.
		if _, ok := document.(*network.HostnameConfigV1Alpha1); ok {
			hostname := network.NewHostnameConfigV1Alpha1()
			hostname.ConfigHostname = name
			document = hostname
		}

		documents = append(documents, document)
	}

	named, err := container.New(documents...)
	if err != nil {
		return nil, fmt.Errorf("assembling: %w", err)
	}

	encoded, err := named.EncodeBytes(encoder.WithComments(encoder.CommentsDisabled))
	if err != nil {
		return nil, fmt.Errorf("encoding: %w", err)
	}

	return encoded, nil
}
