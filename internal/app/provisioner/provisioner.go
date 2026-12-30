// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package provisioner turns virtual machines that boot the HeimdallOS image into one Kubernetes
// cluster. It runs beside them, as a pod in the namespace of a KubeVirt cluster.
//
// The provisioner generates the secrets of the cluster, writes the machine configuration of every
// machine to a Secret that KubeVirt attaches as its NoCloud disk, bootstraps etcd once, and
// publishes the credentials of the cluster. The machines do the rest: they install themselves, and
// a machine that comes back with an empty disk joins the cluster again on its own.
package provisioner

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// MachineLabel names the machine that a virt-launcher pod runs.
const MachineLabel = "catalog.heimdallos.dev/machine"

const (
	// kubernetesPort is the port of kube-apiserver on the machines and of the Services.
	kubernetesPort = 6443
	// stepTimeout bounds one look at the cluster and the actions that follow from it.
	stepTimeout = 2 * time.Minute
	// bootstrapPatience is how long a machine that accepted a bootstrap request may still say that
	// it waits for one, before it is asked again.
	bootstrapPatience = time.Minute
)

// errWaiting marks a condition that the cluster around the machines fulfils in its own time.
var errWaiting = errors.New("waiting")

// Options describe the cluster that a Provisioner looks after.
type Options struct {
	// Name is the name of the cluster. Its control plane machines are <Name>-0, <Name>-1 and so
	// on, its workers <Name>-worker-0 and so on, and its Service is <Name>.
	Name string
	// Namespace holds the machines and everything the provisioner writes.
	Namespace string

	ControlPlanes int
	Workers       int

	// InstallerImage is the image that a machine installs itself from.
	InstallerImage string
	PodSubnet      string
	ServiceSubnet  string

	// Host is the name or address clients outside the namespace reach the Kubernetes API by.
	Host string
	// ExternalService names the Service whose load balancer address takes the place of an empty Host.
	ExternalService string

	// Owner is set on everything the provisioner creates, so that it goes away with the owner.
	Owner metav1.OwnerReference
}

// Provisioner looks after one cluster.
type Provisioner struct {
	Options

	kube   kubernetes.Interface
	nodes  nodeAPI
	logger *zap.Logger

	// seen is the last state logged for a machine, by its name.
	seen map[string]string
	// asked is the instance that accepted the last bootstrap request, and askedAt when it did.
	asked   string
	askedAt time.Time
	// written are the machine configurations that this process has written, by the Secret's name.
	written map[string]map[string][]byte
	// warned is the last warning of each kind.
	warned map[string]string
}

// New returns a provisioner that reaches the surrounding cluster with the client kube.
func New(options Options, kube kubernetes.Interface, logger *zap.Logger) *Provisioner {
	return &Provisioner{
		Options: options,
		kube:    kube,
		nodes:   machineClient{},
		logger:  logger,
		seen:    map[string]string{},
		written: map[string]map[string][]byte{},
		warned:  map[string]string{},
	}
}

// Run looks at the cluster and acts every period until ctx ends.
func (p *Provisioner) Run(ctx context.Context, period time.Duration) {
	ticker := time.NewTicker(period)
	defer ticker.Stop()

	var last string

	for {
		err := p.step(ctx)

		// The same problem every few seconds would bury the rest of the log.
		message := ""
		if err != nil {
			message = err.Error()
		}

		switch {
		case message == last || message == "" || ctx.Err() != nil:
		case errors.Is(err, errWaiting):
			p.logger.Info("still starting: " + message)
		default:
			p.logger.Warn("this did not work and is tried again", zap.Error(err))
		}

		last = message

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// step looks at the cluster once and does what is missing. Every part of it can be repeated.
func (p *Provisioner) step(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, stepTimeout)
	defer cancel()

	addresses, err := p.addresses(ctx)
	if err != nil {
		return err
	}

	saved, err := p.loadState(ctx)
	if err != nil {
		return err
	}

	if err := p.saveAddress(ctx, saved, addresses.host); err != nil {
		return err
	}

	if err := p.writeMachineConfigs(ctx, saved.bundle, addresses); err != nil {
		return err
	}

	machines, err := p.look(ctx, saved.bundle)
	if err != nil {
		return err
	}

	p.warn(saved, machines)

	if err := p.bootstrap(ctx, saved, machines); err != nil {
		return err
	}

	return p.publish(ctx, saved.bundle, addresses, machines)
}

// warn logs what the provisioner sees and can't repair, once for every change.
func (p *Provisioner) warn(saved *state, machines []Machine) {
	quorum := ""
	if lost := lostData(saved.members, machines); lost != nil {
		quorum = fmt.Sprintf("%d of %d control plane machines lost their data (%s): etcd has no quorum, and the cluster does not come back by itself",
			len(lost), len(saved.members), strings.Join(lost, ", "))
	}

	late := ""

	if saved.address.Host != "" {
		var before []string

		for _, m := range machines {
			if m.Address != "" && m.Started.Before(saved.address.Since) {
				before = append(before, m.Name)
			}
		}

		if before != nil {
			late = fmt.Sprintf("the address %s came too late for %s: a machine takes it into its certificate only when it installs itself, "+
				"and clients that use the address refuse this certificate", saved.address.Host, strings.Join(before, ", "))
		}
	}

	for kind, message := range map[string]string{"quorum": quorum, "address": late} {
		if message != "" && message != p.warned[kind] {
			p.logger.Warn(message)
		}

		p.warned[kind] = message
	}
}

// bootstrap records which machines hold etcd data and starts etcd on the first one when none does.
func (p *Provisioner) bootstrap(ctx context.Context, saved *state, machines []Machine) error {
	members := membersAfter(saved.members, machines)
	target := bootstrapTarget(saved.members, machines)

	if target != nil {
		// The recorded instance is still there when an earlier request did not get through.
		if len(saved.members) > 0 && saved.members[target.Name] != target.Instance {
			p.logger.Warn("every control plane machine came back with an empty disk: what the cluster held is lost, and an empty one starts",
				zap.String("machine", target.Name))
		}

		// The record comes first. If the provisioner stops between the two, it finds a machine
		// that is recorded and still waits, and asks it again; the other order could ask a
		// second machine while the first one already runs etcd.
		members = map[string]string{target.Name: target.Instance}
	}

	if err := p.saveMembers(ctx, saved, members); err != nil {
		return err
	}

	if target == nil || (target.Instance == p.asked && time.Since(p.askedAt) < bootstrapPatience) {
		return nil
	}

	if err := p.nodes.Bootstrap(ctx, saved.bundle, target.Address); err != nil {
		return fmt.Errorf("bootstrapping etcd on %s: %w", target.Name, err)
	}

	p.asked, p.askedAt = target.Instance, time.Now()
	p.logger.Info("the machine accepted the request to bootstrap etcd", zap.String("machine", target.Name))

	return nil
}

// machineNames lists the machines of a type.
func (p *Provisioner) machineNames(t machine.Type) []string {
	prefix, count := p.Name, p.ControlPlanes
	if t == machine.TypeWorker {
		prefix, count = p.Name+"-worker", p.Workers
	}

	names := make([]string, count)
	for i := range names {
		names[i] = prefix + "-" + strconv.Itoa(i)
	}

	return names
}

// look asks every control plane machine for its etcd membership. Workers need nothing from the
// provisioner after their configuration, so it does not look at them.
func (p *Provisioner) look(ctx context.Context, bundle *secrets.Bundle) ([]Machine, error) {
	names := p.machineNames(machine.TypeControlPlane)
	machines := make([]Machine, len(names))

	for i, name := range names {
		m, err := p.instance(ctx, name)
		if err != nil {
			return nil, err
		}

		machines[i] = m
	}

	var asked sync.WaitGroup

	for i := range machines {
		m := &machines[i]
		if m.Address == "" {
			continue
		}

		// All at once: a machine that does not answer costs the others no time.
		asked.Go(func() { m.Etcd, m.Problem = p.nodes.Membership(ctx, bundle, m.Address) })
	}

	asked.Wait()
	p.report(machines)

	return machines, nil
}

// instance finds the pod that runs the machine. A pod that is being deleted may still run it, so
// its instance counts, without an address, until the pod is gone.
func (p *Provisioner) instance(ctx context.Context, name string) (Machine, error) {
	m := Machine{Name: name}

	pods, err := p.kube.CoreV1().Pods(p.Namespace).List(ctx, metav1.ListOptions{LabelSelector: MachineLabel + "=" + name})
	if err != nil {
		return m, fmt.Errorf("listing the pods of machine %s: %w", name, err)
	}

	for i := range pods.Items {
		pod := &pods.Items[i]

		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}

		m.Instance = string(pod.UID)

		if pod.DeletionTimestamp != nil {
			m.Address = ""

			break
		}

		if pod.Status.Phase == corev1.PodRunning {
			m.Address = pod.Status.PodIP
			m.Started = startOf(pod)
		}
	}

	return m, nil
}

// startOf returns when the last container of the pod started. The pod itself may be older than the
// configuration of the machine, which its containers wait for.
func startOf(pod *corev1.Pod) time.Time {
	var start time.Time

	for i := range pod.Status.ContainerStatuses {
		if running := pod.Status.ContainerStatuses[i].State.Running; running != nil && running.StartedAt.After(start) {
			start = running.StartedAt.Time
		}
	}

	return start
}

// report notes and logs the state of a machine when it changes.
func (p *Provisioner) report(machines []Machine) {
	for _, m := range machines {
		state := m.state()
		if p.seen[m.Name] == state {
			continue
		}

		// A machine that restarts, as it does after installing itself, forgets the request.
		if m.Instance == p.asked {
			p.asked = ""
		}

		p.seen[m.Name] = state
		fields := []zap.Field{zap.String("machine", m.Name), zap.String("state", state)}

		if m.Problem != nil {
			fields = append(fields, zap.String("reason", lastPart(m.Problem)))
		}

		p.logger.Info("machine changed", fields...)
	}
}

// lastPart is the end of an error's chain, "connection refused" for example. While a machine starts
// this says enough, and the whole chain would look like a failure.
func lastPart(err error) string {
	text := err.Error()
	text = text[strings.LastIndex(text, ": ")+1:]

	// An answer of a machine reads "code = Unavailable desc = ...".
	if _, description, ok := strings.Cut(text, "desc = "); ok {
		text = description
	}

	return strings.Trim(text, ` "`)
}

// addresses are what clients reach the cluster by.
type addresses struct {
	// service is the address of the Service, which the machines use themselves. A name would not
	// do: the machines would have to know the DNS domain of the surrounding cluster.
	service string
	// host is the address for clients outside, or empty.
	host string
}

func (p *Provisioner) addresses(ctx context.Context) (addresses, error) {
	service, err := p.kube.CoreV1().Services(p.Namespace).Get(ctx, p.Name, metav1.GetOptions{})
	if err != nil {
		return addresses{}, fmt.Errorf("reading Service %s: %w", p.Name, err)
	}

	out := addresses{service: service.Spec.ClusterIP, host: p.Host}

	if out.service == "" || out.service == corev1.ClusterIPNone {
		return addresses{}, fmt.Errorf("%w for the address of Service %s", errWaiting, p.Name)
	}

	if err := p.checkAround(out.service); err != nil {
		return addresses{}, err
	}

	if out.host != "" || p.ExternalService == "" {
		return out, nil
	}

	external, err := p.kube.CoreV1().Services(p.Namespace).Get(ctx, p.ExternalService, metav1.GetOptions{})
	if err != nil {
		return addresses{}, fmt.Errorf("reading Service %s: %w", p.ExternalService, err)
	}

	for _, ingress := range external.Status.LoadBalancer.Ingress {
		if out.host = ingress.IP; out.host == "" {
			out.host = ingress.Hostname
		}

		if out.host != "" {
			return out, nil
		}
	}

	// The address goes into the certificate of the API server, so no machine starts without it.
	return addresses{}, fmt.Errorf("%w for the load balancer address of Service %s", errWaiting, p.ExternalService)
}

// serviceName is the name that pods of the surrounding cluster reach the Service by.
func (p *Provisioner) serviceName() string { return p.Name + "." + p.Namespace + ".svc" }

// nodeAPIName is the name of the Service for the node API. It leads to every control plane machine
// that runs, whether or not its Kubernetes API works.
func (p *Provisioner) nodeAPIName() string { return p.Name + "-node-api." + p.Namespace + ".svc" }

func kubernetesURL(host string) string {
	return "https://" + net.JoinHostPort(host, strconv.Itoa(kubernetesPort))
}
