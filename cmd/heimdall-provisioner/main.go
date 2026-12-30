// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Command heimdall-provisioner turns the virtual machines of one release of the HeimdallOS catalog
// application into a Kubernetes cluster; see marketplace/README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/siderolabs/talos/internal/app/provisioner"
)

const (
	// kubeRequestTimeout bounds one request to the surrounding cluster.
	kubeRequestTimeout = 15 * time.Second
	// period is the time between two looks at the machines.
	period = 5 * time.Second
)

// relayed are the Services that kubectl port-forward reaches through this pod, as the end of their
// names by their port: the Kubernetes API and the node API.
var relayed = map[string]string{"6443": "", "50000": "-node-api"}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "heimdall-provisioner:", err)
		os.Exit(1)
	}
}

func run() error {
	options, owner, err := parseFlags()
	if err != nil {
		return err
	}

	config := zap.NewProductionConfig()
	config.Encoding = "console"
	config.DisableCaller = true
	config.EncoderConfig = zap.NewDevelopmentEncoderConfig()

	logger, err := config.Build()
	if err != nil {
		return fmt.Errorf("creating the logger: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	kube, err := surroundingCluster()
	if err != nil {
		return err
	}

	deployment, err := kube.AppsV1().Deployments(options.Namespace).Get(ctx, owner, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("reading Deployment %s: %w", owner, err)
	}

	options.Owner = metav1.OwnerReference{APIVersion: "apps/v1", Kind: "Deployment", Name: deployment.Name, UID: deployment.UID}

	group, ctx := errgroup.WithContext(ctx)

	for port, suffix := range relayed {
		target := net.JoinHostPort(options.Name+suffix+"."+options.Namespace+".svc", port)

		if err := startRelay(ctx, group, port, target, logger); err != nil {
			return err
		}
	}

	group.Go(func() error {
		provisioner.New(options, kube, logger).Run(ctx, period)

		return nil
	})

	if err = group.Wait(); err != nil {
		return fmt.Errorf("passing connections on: %w", err)
	}

	return nil
}

func parseFlags() (provisioner.Options, string, error) {
	var (
		options provisioner.Options
		owner   string
	)

	flag.StringVar(&options.Name, "name", "", "name of the cluster and of its Service")
	flag.StringVar(&options.Namespace, "namespace", "", "namespace of the machines")
	flag.IntVar(&options.ControlPlanes, "control-planes", 1, "number of control plane machines")
	flag.IntVar(&options.Workers, "workers", 0, "number of worker machines")
	flag.StringVar(&options.InstallerImage, "installer-image", "", "image the machines install themselves from")
	flag.StringVar(&options.PodSubnet, "pod-subnet", "", "address range of the pods of the new cluster")
	flag.StringVar(&options.ServiceSubnet, "service-subnet", "", "address range of the Services of the new cluster")
	flag.StringVar(&options.Host, "host", "", "name or address the Kubernetes API is reached by from outside")
	flag.StringVar(&options.ExternalService, "external-service", "", "without --host, take the load balancer address of this Service")
	flag.StringVar(&owner, "owner", "", "Deployment that owns what the provisioner creates")
	flag.Parse()

	for name, value := range map[string]string{
		"name": options.Name, "namespace": options.Namespace, "installer-image": options.InstallerImage,
		"pod-subnet": options.PodSubnet, "service-subnet": options.ServiceSubnet, "owner": owner,
	} {
		if value == "" {
			return options, "", fmt.Errorf("--%s is required", name)
		}
	}

	if options.ControlPlanes < 1 || options.Workers < 0 {
		return options, "", errors.New("--control-planes must be at least 1 and --workers at least 0")
	}

	if err := options.CheckSubnets(); err != nil {
		return options, "", fmt.Errorf("checking the order: %w", err)
	}

	return options, owner, nil
}

func surroundingCluster() (kubernetes.Interface, error) {
	config, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("finding the surrounding cluster: %w", err)
	}

	config.Timeout = kubeRequestTimeout

	kube, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("creating the client of the surrounding cluster: %w", err)
	}

	return kube, nil
}

// startRelay listens on the loopback address, where kubectl port-forward connects to and other pods
// can't.
func startRelay(ctx context.Context, group *errgroup.Group, port, target string, logger *zap.Logger) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return fmt.Errorf("listening on port %s: %w", port, err)
	}

	relay := provisioner.Relay{Target: target, Logger: logger}

	group.Go(func() error { return relay.Serve(ctx, listener) })

	return nil
}
