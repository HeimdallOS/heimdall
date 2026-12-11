// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package container_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	blockcfg "github.com/siderolabs/talos/pkg/machinery/config/types/block"
	containercfg "github.com/siderolabs/talos/pkg/machinery/config/types/container"
)

// newUserVolumeDoc builds a UserVolumeConfig document, the kind which is never read-only.
func newUserVolumeDoc(name string) *blockcfg.UserVolumeConfigV1Alpha1 {
	doc := blockcfg.NewUserVolumeConfigV1Alpha1()
	doc.MetaName = name

	return doc
}

// newInlineDataVolumeDoc builds a InlineDataVolumeConfig document with a single file.
func newInlineDataVolumeDoc(name string) *blockcfg.InlineDataVolumeConfigV1Alpha1 {
	doc := blockcfg.NewInlineDataVolumeConfigV1Alpha1()
	doc.MetaName = name
	doc.FilesConfig = map[string]blockcfg.InlineDataVolumeFileV1Alpha1{
		"app.conf": {FileContents: "key=value\n"},
	}

	return doc
}

// newExternalVolumeDoc builds an ExternalVolumeConfig document, read-only when asked for.
func newExternalVolumeDoc(name string, readOnly bool) *blockcfg.ExternalVolumeConfigV1Alpha1 {
	doc := blockcfg.NewExternalVolumeConfigV1Alpha1()
	doc.MetaName = name
	doc.MountSpec.MountReadOnly = new(readOnly)

	return doc
}

// newExistingVolumeDoc builds an ExistingVolumeConfig document, read-only when asked for.
func newExistingVolumeDoc(name string, readOnly bool) *blockcfg.ExistingVolumeConfigV1Alpha1 {
	doc := blockcfg.NewExistingVolumeConfigV1Alpha1()
	doc.MetaName = name
	doc.MountSpec.MountReadOnly = new(readOnly)

	return doc
}

// validateCrossDocs runs container-level validation over the given documents.
//
// The volume documents are left bare, so their own validation has plenty to say about them; only
// what the cross-document check under test reports is of interest here.
func validateCrossDocs(t *testing.T, docs ...config.Document) error {
	t.Helper()

	ctr, err := container.New(docs...)
	require.NoError(t, err)

	_, err = ctr.ValidateAsClient(validationMode{})

	return err
}

// newVolumeMountContainerDoc builds a ContainerConfig document mounting the named volume.
func newVolumeMountContainerDoc(volumeName string, options ...string) *containercfg.ContainerConfigV1Alpha1 {
	doc := containercfg.NewContainerConfigV1Alpha1()
	doc.MetaName = "app"
	doc.ContainerImage = "docker.io/library/nginx:1.27"
	doc.MountsConfig = []containercfg.ContainerMount{
		{
			VolumeMount: &containercfg.VolumeMount{
				VolumeName:       volumeName,
				MountDestination: "/data",
				MountOpts:        options,
			},
		},
	}

	return doc
}

func TestContainerVolumeMounts(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name         string
		docs         []config.Document
		expectedErrs []string
	}{
		{
			name: "user volume",
			docs: []config.Document{
				newUserVolumeDoc("data"),
				newVolumeMountContainerDoc("data"),
			},
		},
		{
			name: "writable existing volume",
			docs: []config.Document{
				newExistingVolumeDoc("data", false),
				newVolumeMountContainerDoc("data"),
			},
		},
		{
			name: "writable external volume",
			docs: []config.Document{
				newExternalVolumeDoc("data", false),
				newVolumeMountContainerDoc("data"),
			},
		},
		{
			name: "read-only existing volume mounted ro",
			docs: []config.Document{
				newExistingVolumeDoc("data", true),
				newVolumeMountContainerDoc("data", "ro"),
			},
		},
		{
			name: "read-only external volume mounted ro",
			docs: []config.Document{
				newExternalVolumeDoc("data", true),
				newVolumeMountContainerDoc("data", "ro"),
			},
		},
		{
			name: "inline data volume mounted ro",
			docs: []config.Document{
				newInlineDataVolumeDoc("data"),
				newVolumeMountContainerDoc("data", "ro"),
			},
		},
		{
			name: "inline data volume mounted without options",
			docs: []config.Document{
				newInlineDataVolumeDoc("data"),
				newVolumeMountContainerDoc("data"),
			},
		},
		{
			name: "inline data volume mounted rbind",
			docs: []config.Document{
				newInlineDataVolumeDoc("data"),
				newVolumeMountContainerDoc("data", "rbind", "noatime"),
			},
		},
		{
			name: "inline data volume mounted rw",
			docs: []config.Document{
				newInlineDataVolumeDoc("data"),
				newVolumeMountContainerDoc("data", "rw"),
			},
			expectedErrs: []string{
				`container "app": mounts[0]: inline data volume "data" is always read-only, so it can't be mounted with the rw option`,
			},
		},
		{
			name: "inline data volume mounted rshared",
			docs: []config.Document{
				newInlineDataVolumeDoc("data"),
				newVolumeMountContainerDoc("data", "ro", "rshared"),
			},
			expectedErrs: []string{
				`container "app": mounts[0]: inline data volume "data" is always mounted rprivate, so it can't be mounted with the rshared option`,
			},
		},
		{
			name: "volume not configured",
			docs: []config.Document{
				newVolumeMountContainerDoc("nowhere"),
			},
			expectedErrs: []string{
				`container "app": mounts[0]: no UserVolumeConfig, ExistingVolumeConfig, ExternalVolumeConfig or InlineDataVolumeConfig declares volume "nowhere"`,
			},
		},
		{
			// The ID is derived from the document kind and the name, so the prefixed ID is not a name.
			name: "volume named by its ID",
			docs: []config.Document{
				newUserVolumeDoc("data"),
				newVolumeMountContainerDoc("u-data"),
			},
			expectedErrs: []string{
				`container "app": mounts[0]: no UserVolumeConfig, ExistingVolumeConfig, ExternalVolumeConfig or InlineDataVolumeConfig declares volume "u-data"`,
			},
		},
		{
			name: "read-only existing volume mounted writable",
			docs: []config.Document{
				newExistingVolumeDoc("data", true),
				newVolumeMountContainerDoc("data"),
			},
			expectedErrs: []string{
				`container "app": mounts[0]: volume "data" is configured read-only, so it must be mounted with the ro option`,
			},
		},
		{
			name: "read-only external volume mounted rw",
			docs: []config.Document{
				newExternalVolumeDoc("data", true),
				newVolumeMountContainerDoc("data", "rw"),
			},
			expectedErrs: []string{
				`container "app": mounts[0]: volume "data" is configured read-only, so it must be mounted with the ro option`,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := validateCrossDocs(t, test.docs...)

			if len(test.expectedErrs) == 0 {
				if err != nil {
					// The bare volume documents fail their own validation, which is not what this
					// test is about.
					assert.NotContains(t, err.Error(), "mounts[0]")
				}

				return
			}

			require.Error(t, err)

			for _, expectedErr := range test.expectedErrs {
				assert.ErrorContains(t, err, expectedErr)
			}
		})
	}
}
