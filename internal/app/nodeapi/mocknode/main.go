// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package main runs nodeapi of a two-node cluster on a developer's computer, without a virtual machine
// and without Docker.
//
// nodeapi, kube-apiserver and etcd are real. machined is a mock: it has the resources of a node and
// logs what it is asked to do, so a reset resets nothing.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"

	"github.com/siderolabs/talos/internal/app/nodeapi"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

const (
	controlPlaneName = "cp-1"
	workerName       = "worker-1"

	// The port of nodeapi is fixed, so each node needs an address of its own.
	controlPlaneIP = "::1"
	workerIP       = "127.0.0.1"
)

func main() {
	assets := flag.String("assets", "", "the directory with kube-apiserver and etcd; by default they are downloaded once")
	verbose := flag.Bool("v", false, "show the logs of nodeapi, and every read from the mock of machined")

	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: mocknode [flags] [command of a test ...]\n\n"+
			"Without a command, it runs until Ctrl-C. A command gets KUBECONFIG, and its exit code is returned.\n\n")
		flag.PrintDefaults()
	}

	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)

	err := run(ctx, *assets, *verbose, flag.Args())

	stop()

	var code exitCode

	switch {
	case errors.As(err, &code):
		os.Exit(int(code))
	case err != nil:
		log.Fatal(err)
	}
}

// exitCode is the error of a command that ran and failed. It has shown its own message.
type exitCode int

// Error implements error.
func (c exitCode) Error() string { return "exit code " + strconv.Itoa(int(c)) }

// run starts everything in a temporary directory and removes the directory when everything has stopped.
func run(ctx context.Context, assets string, verbose bool, command []string) error {
	// the path of a socket is limited to about 100 bytes, so the directory needs a short name
	dir, err := os.MkdirTemp("", "mocknode")
	if err != nil {
		return fmt.Errorf("creating the working directory: %w", err)
	}

	defer os.RemoveAll(dir) //nolint:errcheck

	parent, cancel := context.WithCancel(ctx)
	defer cancel()

	// whatever fails first ends the rest
	group, ctx := errgroup.WithContext(parent)

	kubeconfig := filepath.Join(dir, "kubeconfig")

	err = start(ctx, group, dir, kubeconfig, assets, verbose)

	switch {
	case err != nil:
	case len(command) > 0:
		err = runCommand(ctx, kubeconfig, command)
	default:
		fmt.Printf(usage, kubeconfig)
		<-ctx.Done()
	}

	cancel()

	// what failed in the background is the reason for the other error
	if failed := group.Wait(); failed != nil {
		return failed //nolint:wrapcheck // it names what failed
	}

	return err
}

// start returns when the cluster is ready and the kubeconfig is written. Everything ends with ctx.
func start(ctx context.Context, group *errgroup.Group, dir, kubeconfig, assets string, verbose bool) error {
	keys, err := newPKI()
	if err != nil {
		return err
	}

	c, err := startCluster(ctx, group, dir, assets, keys)
	if err != nil {
		return err
	}

	if err := startNodes(ctx, group, dir, verbose, c); err != nil {
		return err
	}

	if err := c.waitForNodeAPI(ctx); err != nil {
		return err
	}

	return keys.writeKubeconfig(kubeconfig, c.url)
}

const usage = `
The cluster is ready. In another terminal:

  export KUBECONFIG=%s
  kubectl get nodeinfos,nodeservices
  kubectl --context reader get --raw /apis/node.heimdallos.dev/v1alpha1/kernellogs/worker-1/log

Contexts through kube-apiserver: admin, operator, reader.
Contexts straight to nodeapi of cp-1: direct-admin, direct-operator, direct-reader.

Ctrl-C ends it.
`

func runCommand(ctx context.Context, kubeconfig string, command []string) error {
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Env = append(os.Environ(), "KUBECONFIG="+kubeconfig)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr

	err := cmd.Run()

	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.Exited() {
		return exitCode(exit.ExitCode())
	}

	if err != nil {
		return fmt.Errorf("running %s: %w", command[0], err)
	}

	return nil
}

// startNodes starts nodeapi and the mock of machined for both nodes.
func startNodes(ctx context.Context, group *errgroup.Group, dir string, verbose bool, c *cluster) error {
	logger := zap.NewNop()

	if verbose {
		var err error

		if logger, err = zap.NewDevelopment(); err != nil {
			return fmt.Errorf("creating the logger: %w", err)
		}
	}

	servers := map[string]*nodeapi.Server{}

	for name, machineType := range map[string]machine.Type{
		controlPlaneName: machine.TypeControlPlane,
		workerName:       machine.TypeWorker,
	} {
		st, err := newState(ctx, name, machineType, c)
		if err != nil {
			return err
		}

		socket := filepath.Join(dir, name+".sock")

		if err := newMachined(name, st, c, verbose).start(ctx, group, socket); err != nil {
			return err
		}

		node, connection, err := nodeapi.ConnectMachine(ctx, socket)
		if err != nil {
			return err //nolint:wrapcheck // it names the socket
		}

		context.AfterFunc(ctx, func() { connection.Close() }) //nolint:errcheck

		servers[name] = nodeapi.NewServer(node, logger.Named(name))
	}

	controlPlaneListener, err := listen(ctx, controlPlaneIP)
	if err != nil {
		return err
	}

	group.Go(func() error { return servers[controlPlaneName].Serve(ctx, controlPlaneListener) })

	workerListener, err := listen(ctx, workerIP)
	if err != nil {
		return err
	}

	serveWorker(ctx, group, workerListener, servers[controlPlaneName], servers[workerName])

	return nil
}

func listen(ctx context.Context, ip string) (net.Listener, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(nodeapi.Port)))
	if err != nil {
		return nil, fmt.Errorf("listening for nodeapi, whose port is fixed: %w", err)
	}

	return listener, nil
}

// serveWorker serves nodeapi of the worker.
//
// kube-apiserver finds nodeapi of its own node under the name localhost, which is the address of the
// worker as well. So connections from kube-apiserver go on to the control plane.
func serveWorker(ctx context.Context, group *errgroup.Group, listener net.Listener, controlPlane, worker *nodeapi.Server) {
	server := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
				if hello.ServerName == nodeapi.AggregatedServerName {
					return controlPlane.TLSConfig(ctx).GetConfigForClient(hello)
				}

				return worker.TLSConfig(ctx).GetConfigForClient(hello)
			},
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.TLS.ServerName == nodeapi.AggregatedServerName {
				controlPlane.ServeHTTP(w, r)
			} else {
				worker.ServeHTTP(w, r)
			}
		}),
	}

	group.Go(func() error {
		if err := server.ServeTLS(listener, "", ""); !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serving nodeapi of the worker: %w", err)
		}

		return nil
	})

	context.AfterFunc(ctx, func() { server.Close() }) //nolint:errcheck
}
