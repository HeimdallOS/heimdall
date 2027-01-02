// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/pflag"
)

// kubernetesUpgradeOptions are the flags of talosctl upgrade-k8s.
type kubernetesUpgradeOptions struct {
	endpoint         string
	from, to         string
	prePullImages    bool
	upgradeKubelet   bool
	kubeletImage     string
	apiServerImage   string
	controllerImage  string
	schedulerImage   string
	proxyImage       string
	manifestsForce   bool
	manifestsNoPrune bool
	inventoryPolicy  string
	reconcileTimeout time.Duration
}

// stringFlag and boolFlag bind a flag of upgrade-k8s to its option.
type (
	stringFlag struct {
		value *string
		usage string
	}
	boolFlag struct {
		value    *bool
		fallback bool
		usage    string
	}
)

func (k *kubernetesUpgradeOptions) stringFlags() map[string]stringFlag {
	return map[string]stringFlag{
		"endpoint":                   {&k.endpoint, "Kubernetes API endpoint the upgrade reaches the cluster through; the cluster endpoint when not set"},
		"from":                       {&k.from, "Kubernetes version to upgrade from; detected when not set"},
		"to":                         {&k.to, "Kubernetes version to upgrade to"},
		"kubelet-image":              {&k.kubeletImage, "kubelet image repository"},
		"apiserver-image":            {&k.apiServerImage, "kube-apiserver image repository"},
		"controller-manager-image":   {&k.controllerImage, "kube-controller-manager image repository"},
		"scheduler-image":            {&k.schedulerImage, "kube-scheduler image repository"},
		"proxy-image":                {&k.proxyImage, "kube-proxy image repository"},
		"manifests-inventory-policy": {&k.inventoryPolicy, "MustMatch, AdoptIfNoInventory or AdoptAll"},
	}
}

func (k *kubernetesUpgradeOptions) boolFlags() map[string]boolFlag {
	return map[string]boolFlag{
		"pre-pull-images":    {&k.prePullImages, true, "Pre-pull the images before the upgrade"},
		"upgrade-kubelet":    {&k.upgradeKubelet, true, "Upgrade the kubelet on every node"},
		"manifests-force":    {&k.manifestsForce, false, "Recreate objects whose immutable fields change"},
		"manifests-no-prune": {&k.manifestsNoPrune, false, "Keep objects that the new manifests no longer contain"},
	}
}

func bindKubernetesUpgradeFlag(flags *pflag.FlagSet, name string, opts *options) error {
	k := &opts.k8s
	if f, ok := k.stringFlags()[name]; ok {
		flags.StringVar(f.value, name, "", f.usage)
		return nil
	}
	if f, ok := k.boolFlags()[name]; ok {
		flags.BoolVar(f.value, name, f.fallback, f.usage)
		return nil
	}
	if name == "manifests-reconcile-timeout" {
		flags.DurationVar(&k.reconcileTimeout, name, 0, "How long to wait for the applied objects; zero skips the wait")
		return nil
	}
	return fmt.Errorf("translation table has no handler for --%s", name)
}

// kubernetesUpgradeRequest builds a KubernetesUpgrade with only the fields whose flags were set,
// so that the defaults stay those of the server.
func kubernetesUpgradeRequest(opts *options, operands []string) (invocation, error) {
	if len(operands) != 0 {
		return invocation{}, fmt.Errorf("upgrade-k8s takes no positional arguments")
	}
	if len(opts.nodes) > 1 {
		return invocation{}, fmt.Errorf("upgrade-k8s upgrades the whole cluster from one control plane node; give at most one --nodes hostname, or none")
	}
	k := opts.k8s
	if k.to == "" {
		return invocation{}, fmt.Errorf("upgrade-k8s needs --to with the Kubernetes version to upgrade to, such as --to 1.38.1")
	}
	spec := map[string]any{"toVersion": k.to}
	set := func(flag, field string, value any) {
		if opts.changed[flag] {
			spec[field] = value
		}
	}
	set("endpoint", "endpoint", k.endpoint)
	set("from", "fromVersion", k.from)
	set("pre-pull-images", "prePullImages", k.prePullImages)
	set("upgrade-kubelet", "upgradeKubelet", k.upgradeKubelet)
	set("kubelet-image", "kubeletImage", k.kubeletImage)
	set("apiserver-image", "apiServerImage", k.apiServerImage)
	set("controller-manager-image", "controllerManagerImage", k.controllerImage)
	set("scheduler-image", "schedulerImage", k.schedulerImage)
	set("proxy-image", "proxyImage", k.proxyImage)
	manifests := map[string]any{}
	if opts.changed["manifests-force"] {
		manifests["force"] = k.manifestsForce
	}
	if opts.changed["manifests-no-prune"] {
		manifests["noPrune"] = k.manifestsNoPrune
	}
	if opts.changed["manifests-inventory-policy"] {
		manifests["inventoryPolicy"] = k.inventoryPolicy
	}
	if opts.changed["manifests-reconcile-timeout"] {
		manifests["reconcileTimeout"] = k.reconcileTimeout.String()
	}
	if len(manifests) > 0 {
		spec["manifests"] = manifests
	}
	body, err := json.Marshal(map[string]any{
		"apiVersion": "node.heimdallos.dev/v1alpha1",
		"kind":       "KubernetesUpgrade",
		"metadata":   map[string]any{"generateName": "kubernetes-upgrade-"},
		"spec":       spec,
	})
	if err != nil {
		return invocation{}, fmt.Errorf("encoding KubernetesUpgrade: %w", err)
	}
	endpoint := apiPath + "kubernetesupgrades"
	if opts.dryRun {
		endpoint += "?dryRun=All"
	}
	call := invocation{
		Args: []string{"create", "--raw", endpoint, "-f", "-"},
		Body: string(body),
		Wait: &kubernetesUpgradeWait{dryRun: opts.dryRun},
	}
	if len(opts.nodes) == 1 {
		call.Note = "--nodes is not needed: the control plane node whose kube-apiserver receives the request runs the upgrade"
	}
	return call, nil
}
