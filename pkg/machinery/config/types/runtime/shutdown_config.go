// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime

//docgen:jsonschema

import (
	"fmt"
	"time"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/internal/registry"
	"github.com/siderolabs/talos/pkg/machinery/config/types/meta"
	"github.com/siderolabs/talos/pkg/machinery/config/validation"
)

// ShutdownConfigKind is a shutdown config document kind.
const ShutdownConfigKind = "ShutdownConfig"

func init() {
	registry.Register(ShutdownConfigKind, func(version string) config.Document {
		switch version {
		case "v1alpha1": //nolint:goconst
			return &ShutdownConfigV1Alpha1{}
		default:
			return nil
		}
	})
}

// Check interfaces.
var (
	_ config.ShutdownConfig = &ShutdownConfigV1Alpha1{}
	_ config.Validator      = &ShutdownConfigV1Alpha1{}
)

// Shutdown timeout limits.
const (
	// DefaultShutdownTimeout is the shutdown timeout used when no ShutdownConfig document sets one.
	DefaultShutdownTimeout = 10 * time.Minute
	// MinShutdownTimeout is the shortest shutdown timeout: stopping the pods alone can take up to three minutes.
	MinShutdownTimeout = 3 * time.Minute
	// MaxShutdownTimeout is the longest shutdown timeout.
	MaxShutdownTimeout = 24 * time.Hour
)

// ShutdownConfigV1Alpha1 is a shutdown config document.
//
//	description: |
//	  ShutdownConfig limits how long the node takes to stop before a reboot, a shutdown or an upgrade.
//
//	  The node stops its pods, drains itself, stops its services and unmounts its volumes before it
//	  reboots or powers off. Any of these steps can wait for something that never answers: a volume
//	  whose NFS server or Ceph cluster went away, or a Kubernetes API that is unreachable. When the
//	  timeout passes, the node logs the step it is waiting for, syncs its filesystems and reboots or
//	  powers off without finishing the remaining steps.
//
//	  An upgrade is bounded up to the moment the new version is written to the disk: when the timeout
//	  passes before that, the node reboots into the version it runs now. Writing the new version is not
//	  interrupted, and the steps after it get a timeout of their own.
//
//	  Draining the node and leaving etcd each get a fifth of the timeout (two minutes by default).
//	  `talosctl reboot --mode force` still skips all of these steps.
//	examples:
//	  - value: exampleShutdownConfigV1Alpha1()
//	alias: ShutdownConfig
//	schemaRoot: true
//	schemaMeta: v1alpha1/ShutdownConfig
type ShutdownConfigV1Alpha1 struct {
	meta.Meta `yaml:",inline"`

	//   description: |
	//     The longest time the node spends stopping before it reboots or powers off.
	//
	//     Default value is 10 minutes, minimum value is 3 minutes, maximum value is 24 hours.
	//   schema:
	//     type: string
	//     pattern: ^[-+]?(((\d+(\.\d*)?|\d*(\.\d+)+)([nuµm]?s|m|h))|0)+$
	ShutdownTimeout time.Duration `yaml:"timeout,omitempty"`
}

// NewShutdownConfigV1Alpha1 creates a new shutdown config document.
func NewShutdownConfigV1Alpha1() *ShutdownConfigV1Alpha1 {
	return &ShutdownConfigV1Alpha1{
		MetaKind:       ShutdownConfigKind,
		MetaAPIVersion: "v1alpha1",
	}
}

func exampleShutdownConfigV1Alpha1() *ShutdownConfigV1Alpha1 {
	cfg := NewShutdownConfigV1Alpha1()
	cfg.ShutdownTimeout = 15 * time.Minute

	return cfg
}

// Clone implements config.Document interface.
func (s *ShutdownConfigV1Alpha1) Clone() config.Document {
	return s.DeepCopy()
}

// ShutdownConfigSignal implements config.ShutdownConfig interface.
func (s *ShutdownConfigV1Alpha1) ShutdownConfigSignal() {}

// Timeout implements config.ShutdownConfig interface.
func (s *ShutdownConfigV1Alpha1) Timeout() time.Duration {
	if s.ShutdownTimeout == 0 {
		return DefaultShutdownTimeout
	}

	return s.ShutdownTimeout
}

// Validate implements config.Validator interface.
func (s *ShutdownConfigV1Alpha1) Validate(validation.RuntimeMode, ...validation.Option) ([]string, error) {
	if s.ShutdownTimeout == 0 {
		return nil, nil
	}

	if s.ShutdownTimeout < MinShutdownTimeout || s.ShutdownTimeout > MaxShutdownTimeout {
		return nil, fmt.Errorf("shutdown timeout %s is out of range: set a value between %s and %s, or leave it empty for the default of %s",
			s.ShutdownTimeout, MinShutdownTimeout, MaxShutdownTimeout, DefaultShutdownTimeout)
	}

	return nil, nil
}
