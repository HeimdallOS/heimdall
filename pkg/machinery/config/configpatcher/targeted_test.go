// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package configpatcher_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	"github.com/siderolabs/talos/pkg/machinery/config/configpatcher"
	"github.com/siderolabs/talos/pkg/machinery/config/types/runtime/extensions"
)

func applyPatches(t *testing.T, data []byte, patches ...string) []byte {
	t.Helper()

	loaded, err := configpatcher.LoadPatches(patches)
	require.NoError(t, err)

	out, err := configpatcher.Apply(configpatcher.WithBytes(data), loaded)
	require.NoError(t, err)

	result, err := out.Bytes()
	require.NoError(t, err)

	return result
}

func TestTargetedPatch(t *testing.T) {
	base := string(configMultidoc) + `---
apiVersion: v1alpha1
kind: ExtensionServiceConfig
name: bar
environment: [KEEP=ME]
`
	patches, err := configpatcher.LoadPatches([]string{
		`target: {kind: ExtensionServiceConfig, name: foo}
patch:
  - op: replace
    path: /environment/0
    value: FOO=BAZ`,
		`{"target":{"kind":"v1alpha1"},"patch":[{"op":"replace","path":"/machine/network/hostname","value":"new-host"}]}`,
		`target: {kind: SideroLinkConfig}
patch: [{op: test, path: /kind, value: SideroLinkConfig}]`,
	})
	require.NoError(t, err)

	cfg, err := configloader.NewFromBytes([]byte(base))
	require.NoError(t, err)

	for _, input := range []configpatcher.Input{configpatcher.WithBytes([]byte(base)), configpatcher.WithConfig(cfg)} {
		out, err := configpatcher.Apply(input, patches)
		require.NoError(t, err)

		result, err := out.Bytes()
		require.NoError(t, err)
		require.Contains(t, string(result), "hostname: new-host")
		require.Contains(t, string(result), "FOO=BAZ")
		require.NotContains(t, string(result), "FOO=BAR")
		require.Contains(t, string(result), "KEEP=ME")
		require.Contains(t, string(result), "jointoken=secret&user=alice")

		patched, err := out.Config()
		require.NoError(t, err)
		require.Len(t, patched.Documents(), 4)
	}
}

func TestTargetedPatchRequiresSingleMatch(t *testing.T) {
	base := string(configMultidoc) + `---
apiVersion: v1alpha1
kind: ExtensionServiceConfig
name: bar
`

	for _, tc := range []struct{ name, target, reason string }{
		{"rejects ambiguous kinds", "kind: ExtensionServiceConfig", "multiple documents"},
		{"rejects missing names", "kind: ExtensionServiceConfig, name: missing", "no document"},
		{"rejects missing kinds", "kind: Missing", "no document"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			patches, err := configpatcher.LoadPatches([]string{"target: {" + tc.target + "}\npatch: []"})
			require.NoError(t, err)

			_, err = configpatcher.Apply(configpatcher.WithBytes([]byte(base)), patches)
			require.ErrorContains(t, err, tc.reason)
		})
	}
}

// Each row exercises a distinct list type in the legacy machine configuration
// through both the strategic and targeted patch formats.
func TestListReplacement(t *testing.T) {
	for _, tc := range []struct{ path, before, after string }{
		{"machine/certSANs", "old", "new"},
		{"machine/network/nameservers", "192.0.2.1", "192.0.2.2"},
		{"machine/kubelet/extraArgs/example", "old", "new"},
		{"machine/acceptedCAs", "{crt: YQ==}", "{crt: Yg==}"},
		{"machine/files", "{path: old}", "{path: new}"},
		{"machine/kubelet/extraMounts", "{source: old}", "{source: new}"},
		{"machine/kubelet/extraMounts/0/uidMappings", "{hostID: 1}", "{hostID: 2}"},
		{"machine/network/interfaces", "{interface: old}", "{interface: new}"},
		{"machine/network/interfaces/0/vlans", "{vlanId: 1}", "{vlanId: 2}"},
		{"machine/network/interfaces/0/routes", "{gateway: old}", "{gateway: new}"},
		{"machine/network/interfaces/0/bond/deviceSelectors", "{driver: old}", "{driver: new}"},
		{"machine/network/interfaces/0/wireguard/peers", "{publicKey: old}", "{publicKey: new}"},
		{"machine/network/extraHostEntries", "{ip: 1.1.1.1}", "{ip: 2.2.2.2}"},
		{"machine/seccompProfiles", "{name: old}", "{name: new}"},
		{"machine/systemDiskEncryption/state/keys", "{slot: 1}", "{slot: 2}"},
		{"machine/pods", "{kind: old}", "{kind: new}"},
		{"machine/disks", "{device: old}", "{device: new}"},
		{"machine/disks/0/partitions", "{mountpoint: old}", "{mountpoint: new}"},
		{"machine/install/extensions", "{image: old}", "{image: new}"},
		{"machine/kernel/modules", "{name: old}", "{name: new}"},
		{"machine/logging/destinations", "{format: old}", "{format: new}"},
		{"cluster/apiServer/extraVolumes", "{hostPath: old}", "{hostPath: new}"},
		{"cluster/apiServer/admissionControl", "{name: old}", "{name: new}"},
		{"cluster/apiServer/authorizationConfig", "{name: old}", "{name: new}"},
		{"cluster/inlineManifests", "{name: old}", "{name: new}"},
		{"cluster/network/podSubnets", "10.1.0.0/16", "10.2.0.0/16"},
		{"machine/registries/mirrors/example/endpoints", "old", "new"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			base := listConfig(tc.path, tc.before, false)
			want := listConfig(tc.path, tc.after, false)
			strategic := listConfig(tc.path, tc.after, true)
			targeted := "target: {kind: v1alpha1}\npatch: [{op: replace, path: /" + tc.path + ", value: [" + tc.after + "]}]"

			for _, patch := range []string{strategic, targeted} {
				actual := applyPatches(t, []byte(base), patch)
				require.YAMLEq(t, normalized(t, []byte(want)), normalized(t, actual), patch)
			}
		})
	}
}

func listConfig(path, item string, replace bool) string {
	marker := ""
	if replace {
		marker = "{$patch: replace}, "
	}

	body := "[" + marker + item + "]"
	keys := strings.Split(path, "/")

	for i, key := range slices.Backward(keys) {
		switch {
		case key != "0":
			body = "{" + key + ": " + body + "}"
		case keys[i-1] == "interfaces":
			body = "[{interface: eth0, " + body[1:] + "]"
		default:
			// Ordinary parent lists append whole items. Replace those parents
			// explicitly to address the same item as the JSON pointer.
			body = "[" + marker + body + "]"
		}
	}

	return "{version: v1alpha1, " + body[1:]
}

func normalized(t *testing.T, data []byte) string {
	t.Helper()

	cfg, err := configloader.NewFromBytes(data)
	require.NoError(t, err)

	out, err := configpatcher.WithConfig(cfg).Bytes()
	require.NoError(t, err)

	return string(out)
}

func TestStrategicLists(t *testing.T) {
	for _, tc := range []struct{ name, base, patch, expected string }{
		{
			"appends by default",
			"machine: {certSANs: [old]}",
			"machine: {certSANs: [new]}",
			"machine: {certSANs: [old, new]}",
		},
		{
			"clears lists",
			"machine: {certSANs: [old]}",
			"machine: {certSANs: [{$patch: replace}]}",
			"machine: {certSANs: []}",
		},
		{
			"creates missing parents",
			"machine: {}",
			"machine: {network: {nameservers: [{$patch: replace}, 1.1.1.1]}}",
			"machine: {network: {nameservers: [1.1.1.1]}}",
		},
		{
			"replaces nested VLANs by interface",
			"machine: {network: {interfaces: [{interface: eth0}, {interface: eth1, vlans: [{vlanId: 1}]}]}}",
			"machine: {network: {interfaces: [{interface: eth1, vlans: [{$patch: replace}, {vlanId: 2}]}]}}",
			"machine: {network: {interfaces: [{interface: eth0}, {interface: eth1, vlans: [{vlanId: 2}]}]}}",
		},
		{
			"replaces nested addresses by device selector",
			"machine: {network: {interfaces: [{deviceSelector: {driver: a}, addresses: [a]}, {deviceSelector: {driver: b}, addresses: [b]}]}}",
			"machine: {network: {interfaces: [{deviceSelector: {driver: b}, addresses: [{$patch: replace}, new]}]}}",
			"machine: {network: {interfaces: [{deviceSelector: {driver: a}, addresses: [a]}, {deviceSelector: {driver: b}, addresses: [new]}]}}",
		},
		{
			"replaces nested addresses by a selector for physical devices",
			"machine: {network: {interfaces: [{deviceSelector: {physical: true}, addresses: [a]}, {deviceSelector: {physical: false}, addresses: [b]}]}}",
			"machine: {network: {interfaces: [{deviceSelector: {physical: true}, addresses: [{$patch: replace}, new]}]}}",
			"machine: {network: {interfaces: [{deviceSelector: {physical: true}, addresses: [new]}, {deviceSelector: {physical: false}, addresses: [b]}]}}",
		},
		{
			"adds to the device with the same selector without a marker",
			"machine: {network: {interfaces: [{deviceSelector: {physical: true, driver: a}, addresses: [a]}, {deviceSelector: {physical: true}, addresses: [b]}]}}",
			"machine: {network: {interfaces: [{deviceSelector: {physical: true}, addresses: [new]}]}}",
			"machine: {network: {interfaces: [{deviceSelector: {physical: true, driver: a}, addresses: [a]}, {deviceSelector: {physical: true}, addresses: [b, new]}]}}",
		},
		{
			"ignores a second marker in a replaced list",
			"machine: {disks: [{device: old, partitions: [{mountpoint: old}]}]}",
			"machine: {disks: [{$patch: replace}, {device: new, partitions: [{$patch: replace}, {mountpoint: new}]}]}",
			"machine: {disks: [{device: new, partitions: [{mountpoint: new}]}]}",
		},
		{
			"keeps YAML anchors without a marker",
			"machine: {certSANs: [old]}",
			"machine: {certSANs: &sans [new]}\ncluster: {apiServer: {certSANs: *sans}}",
			"machine: {certSANs: [old, new]}\ncluster: {apiServer: {certSANs: [new]}}",
		},
		{
			"replaces the list in the named admission plugin",
			"cluster: {apiServer: {admissionControl: [{name: A, configuration: {items: [old]}}]}}",
			"cluster: {apiServer: {admissionControl: [{name: A, configuration: {items: [{$patch: replace}, new]}}]}}",
			"cluster: {apiServer: {admissionControl: [{name: A, configuration: {items: [new]}}]}}",
		},
		{
			"replaces addresses by VLAN ID",
			"machine: {network: {interfaces: [{interface: eth1, vlans: [{vlanId: 1, addresses: [old]}]}]}}",
			"machine: {network: {interfaces: [{interface: eth1, vlans: [{vlanId: 1, addresses: [{$patch: replace}, new]}]}]}}",
			"machine: {network: {interfaces: [{interface: eth1, vlans: [{vlanId: 1, addresses: [new]}]}]}}",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := applyPatches(t, []byte("version: v1alpha1\n"+tc.base), tc.patch)
			require.YAMLEq(t, normalized(t, []byte("version: v1alpha1\n"+tc.expected)), string(result))
		})
	}
}

func TestReplaceNamedList(t *testing.T) {
	result := applyPatches(t, configMultidoc, `apiVersion: v1alpha1
kind: ExtensionServiceConfig
name: foo
environment:
  - $patch: replace
  - ONLY=ME
`)
	require.NotContains(t, string(result), "FOO=BAR")
	require.Contains(t, string(result), "ONLY=ME")
	require.Contains(t, string(result), "mountPath: /etc/foo")
}

func TestMalformedPatches(t *testing.T) {
	const noEffect = "has no effect"

	for _, tc := range []struct{ name, patch, reason string }{
		{"a marker after an item", "machine: {pods: [{kind: old}, {$patch: replace}]}", "at the start of the list"},
		{"a marker with other keys", "machine: {pods: [{$patch: replace, name: invalid}]}", "at the start of the list"},
		{"a marker with a typing error", "machine: {pods: [{$patch: replac}, {kind: new}]}", noEffect},
		{"a marker in a map", "machine: {nodeLabels: {$patch: replace, new: label}}", noEffect},
		{"a marker in a map with arguments", "apiVersion: v1alpha1\nkind: KubeletConfig\nextraArgs: {$patch: replace, new: y}", noEffect},
		{"a deletion that an alias repeats", "machine: {nodeLabels: &delete {$patch: delete}, sysctls: *delete}", noEffect},
		{"a list with an anchor", "machine: {certSANs: &sans [{$patch: replace}, new]}\ncluster: {apiServer: {certSANs: *sans}}", "YAML anchor"},
		{"a list below an anchor", "machine: &machine {certSANs: [{$patch: replace}, new]}", "YAML anchor"},
		{"a marker with an anchor", "machine: {certSANs: [&marker {$patch: replace}, new], pods: [*marker]}", "YAML anchor"},
		{"a list in a merge key", "machine: {<<: {certSANs: [{$patch: replace}, new]}}", "merge key"},
		{"a target without a kind", "target: {name: foo}\npatch: []", "requires target.kind"},
		{"a target with an unknown key", "target: {kind: foo, typo: bad}\npatch: []", "consists of target.kind"},
		{"a target with an empty name", "target: {kind: foo, name: }\npatch: []", "is empty"},
		{"a target with an empty string as its name", "target: {kind: foo, name: ''}\npatch: []", "is empty"},
		{"two documents", "target: {kind: foo}\npatch: []\n---\npatch: []", "separate patch argument"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := configpatcher.LoadPatch([]byte(tc.patch))
			require.ErrorContains(t, err, tc.reason)
		})
	}
}

// The items of an ordinary list are appended, so there is no old list inside of them to replace.
func TestReplacementInsideAppendedItem(t *testing.T) {
	base := []byte(`apiVersion: v1alpha1
kind: WireguardConfig
name: wg0
peers: [{publicKey: X, allowedIPs: [10.1.0.0/16]}]
`)
	patches, err := configpatcher.LoadPatches([]string{`apiVersion: v1alpha1
kind: WireguardConfig
name: wg0
peers: [{publicKey: X, allowedIPs: [{$patch: replace}, 10.2.0.0/16]}]
`})
	require.NoError(t, err)

	_, err = configpatcher.Apply(configpatcher.WithBytes(base), patches)
	require.ErrorContains(t, err, `patch replace: document v1alpha1/WireguardConfig: a list inside an item of "peers" cannot be replaced: put {$patch: replace} at the start of "peers"`)
}

func TestTargetedPatchKeepsPlainValues(t *testing.T) {
	base := []byte(`apiVersion: v1alpha1
kind: KubeNodeConfig
labels:
  release: 1.30
  2: number
annotations:
  example.com/build: 0x10
  example.com/rotated: 2026-12-31
`)
	result := applyPatches(t, base, `target: {kind: KubeNodeConfig}
patch: [{op: add, path: /labels/new, value: label}]`)

	require.YAMLEq(t, normalized(t, []byte(`apiVersion: v1alpha1
kind: KubeNodeConfig
labels: {release: "1.30", "2": number, new: label}
annotations: {example.com/build: "0x10", example.com/rotated: "2026-12-31"}
`)), string(result))
}

func TestTargetedPatchKeepsTheModeOfAVolume(t *testing.T) {
	base := []byte(`apiVersion: v1alpha1
kind: UserVolumeConfig
name: shared
provisioning: {diskSelector: {match: "true"}, maxSize: 50GiB}
mount: {mode: 0o2770}
`)

	for _, tc := range []struct{ name, op, size, mode string }{
		{"in a field that the patch leaves alone", "{op: replace, path: /provisioning/maxSize, value: 100GiB}", "100GiB", "0o2770"},
		{"in the patch", "{op: replace, path: /mount/mode, value: 0o750}", "50GiB", "0o750"},
		{"in the patch, in the short form", "{op: replace, path: /mount, value: {mode: 0750}}", "50GiB", "0o750"},
		{"in a test operation", "{op: test, path: /mount/mode, value: 0o2770}", "50GiB", "0o2770"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := string(applyPatches(t, base, "target: {kind: UserVolumeConfig}\npatch: ["+tc.op+"]"))

			require.Contains(t, result, "maxSize: "+tc.size)
			require.Contains(t, result, "mode: "+tc.mode)
		})
	}
}

func TestTargetedPatchKeepsLiteralsInStrings(t *testing.T) {
	base := []byte("apiVersion: v1alpha1\nkind: KubeNodeConfig\nlabels: {old: x}\n")

	for _, literal := range []string{"1.30", "0750", "0x10", "2026-12-31", "1e3", "7"} {
		t.Run(literal, func(t *testing.T) {
			result := applyPatches(t, base, "target: {kind: KubeNodeConfig}\npatch: [{op: add, path: /labels/new, value: "+literal+"}]")

			expected := fmt.Sprintf("apiVersion: v1alpha1\nkind: KubeNodeConfig\nlabels: {old: x, new: %q}\n", literal)
			require.YAMLEq(t, normalized(t, []byte(expected)), string(result))
		})
	}
}

func TestTargetedPatchLoadsTheResult(t *testing.T) {
	for _, tc := range []struct{ name, patch, reason string }{
		{"an unknown field", "[{op: add, path: /typo, value: 1}]", "unknown keys"},
		{"a list that is not there", "[{op: add, path: /typo/-, value: 1}]", "an empty list or map counts as missing"},
		{"a document that already exists", "[{op: replace, path: /name, value: other}]", "duplicate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			patches, err := configpatcher.LoadPatches([]string{"target: {kind: ExtensionServiceConfig, name: foo}\npatch: " + tc.patch})
			require.NoError(t, err)

			_, err = configpatcher.Apply(configpatcher.WithBytes([]byte(string(configMultidoc)+`---
apiVersion: v1alpha1
kind: ExtensionServiceConfig
name: other
`)), patches)
			require.ErrorContains(t, err, tc.reason)
			require.ErrorContains(t, err, `"ExtensionServiceConfig/foo"`)
		})
	}
}

func TestTargetedPatchPreservesStringsAndDocumentOrder(t *testing.T) {
	base := []byte(`apiVersion: v1alpha1
kind: ExtensionServiceConfig
name: on
environment: [off]
---
apiVersion: v1alpha1
kind: ExtensionServiceConfig
name: next
environment: [on]
`)
	patch := `target: {kind: ExtensionServiceConfig, name: on}
patch:
  - {op: test, path: /environment/0, value: off}
  - {op: add, path: /environment/-, value: extra}`
	result := applyPatches(t, base, patch)
	cfg, err := configloader.NewFromBytes(result)
	require.NoError(t, err)

	docs := cfg.Documents()
	require.Len(t, docs, 2)

	for i, want := range []struct {
		name string
		env  []string
	}{
		{"on", []string{"off", "extra"}},
		{"next", []string{"on"}},
	} {
		service, ok := docs[i].(*extensions.ServiceConfigV1Alpha1)
		require.True(t, ok)
		require.Equal(t, want.name, service.Name())
		require.Equal(t, want.env, service.Environment())
	}
}

func TestTargetedPatchFailureStopsFurtherPatches(t *testing.T) {
	patches, err := configpatcher.LoadPatches([]string{
		"target: {kind: ExtensionServiceConfig, name: foo}\npatch: [{op: test, path: /name, value: wrong}]",
		"machine: {certSANs: [never]}",
	})
	require.NoError(t, err)

	out, err := configpatcher.Apply(configpatcher.WithBytes(configMultidoc), patches)
	require.ErrorContains(t, err, "ExtensionServiceConfig/foo")
	require.Nil(t, out)
}

func TestTargetedPatchMatchesImplicitLegacyVersion(t *testing.T) {
	base := []byte("machine: {certSANs: [old]}\n---\napiVersion: v1alpha1\nkind: DummyLinkConfig\nname: patch-a\n")
	result := applyPatches(t, base, `target: {kind: v1alpha1}
patch: [{op: replace, path: /machine/certSANs/0, value: new}]`)
	require.Contains(t, string(result), "- new")
	require.Contains(t, string(result), "name: patch-a")
}
