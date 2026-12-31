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

func bindKubernetesUpgradeFlag(flags *pflag.FlagSet, name string, opts *options) error {
	k := &opts.k8s
	switch name {
	case "endpoint":
		flags.StringVar(&k.endpoint, name, "", "Kubernetes API endpoint the upgrade reaches the cluster through; the cluster endpoint when not set")
	case "from":
		flags.StringVar(&k.from, name, "", "Kubernetes version to upgrade from; detected when not set")
	case "to":
		flags.StringVar(&k.to, name, "", "Kubernetes version to upgrade to")
	case "pre-pull-images":
		flags.BoolVar(&k.prePullImages, name, true, "Pre-pull the images before the upgrade")
	case "upgrade-kubelet":
		flags.BoolVar(&k.upgradeKubelet, name, true, "Upgrade the kubelet on every node")
	case "kubelet-image":
		flags.StringVar(&k.kubeletImage, name, "", "kubelet image repository")
	case "apiserver-image":
		flags.StringVar(&k.apiServerImage, name, "", "kube-apiserver image repository")
	case "controller-manager-image":
		flags.StringVar(&k.controllerImage, name, "", "kube-controller-manager image repository")
	case "scheduler-image":
		flags.StringVar(&k.schedulerImage, name, "", "kube-scheduler image repository")
	case "proxy-image":
		flags.StringVar(&k.proxyImage, name, "", "kube-proxy image repository")
	case "manifests-force":
		flags.BoolVar(&k.manifestsForce, name, false, "Recreate objects whose immutable fields change")
	case "manifests-no-prune":
		flags.BoolVar(&k.manifestsNoPrune, name, false, "Keep objects that the new manifests no longer contain")
	case "manifests-inventory-policy":
		flags.StringVar(&k.inventoryPolicy, name, "", "MustMatch, AdoptIfNoInventory or AdoptAll")
	case "manifests-reconcile-timeout":
		flags.DurationVar(&k.reconcileTimeout, name, 0, "How long to wait for the applied objects; zero skips the wait")
	default:
		return fmt.Errorf("translation table has no handler for --%s", name)
	}
	return nil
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
