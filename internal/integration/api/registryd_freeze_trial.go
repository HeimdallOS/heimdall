// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_api

package api

import (
	"context"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/siderolabs/talos/internal/integration/base"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// FreezeTrialSuite is a TRIAL.
type FreezeTrialSuite struct {
	base.K8sSuite
}

// SuiteName returns the name of the suite.
func (suite *FreezeTrialSuite) SuiteName() string {
	return "api.FreezeTrialSuite"
}

// TestFreeze freezes three services and logs what the node makes of it.
func (suite *FreezeTrialSuite) TestFreeze() {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()

	ip := suite.RandomDiscoveredNodeInternalIP(machine.TypeControlPlane)
	nodeCtx := client.WithNode(ctx, ip)
	frozen := []string{"registryd", "trustd", "nodeapi"}

	node, err := suite.GetK8sNodeByInternalIP(ctx, ip)
	suite.Require().NoError(err)

	signal := func(signal string, pids map[string]int32) {
		command := "kill " + signal
		for _, pid := range pids {
			command += " " + strconv.Itoa(int(pid))
		}

		// the image has no kill program, but its shell can do it
		for _, pid := range pids {
			command += " && while read -r line; do case $line in State:*) echo $line;; esac; done < /proc/" + strconv.Itoa(int(pid)) + "/status"
		}

		start := time.Now()
		out, exitCode := suite.RunDebugContainer(ctx, ip, "sh", "-c", command)
		suite.T().Logf("TRIAL %s: exit code %d, output %q, took %s", command, exitCode, out, time.Since(start).Round(time.Second))
		suite.Require().Zero(exitCode, out)
	}

	pids := func() map[string]int32 {
		found := map[string]int32{}

		resp, err := suite.Client.Processes(nodeCtx)
		suite.Require().NoError(err)

		for _, msg := range resp.GetMessages() {
			for _, process := range msg.GetProcesses() {
				for _, name := range frozen {
					if process.GetCommand() == name {
						found[name] = process.GetPid()
					}
				}
			}
		}

		return found
	}

	report := func(when string) {
		resp, err := suite.Client.ServiceList(nodeCtx)
		suite.Require().NoError(err)

		for _, msg := range resp.GetMessages() {
			for _, service := range msg.GetServices() {
				for _, name := range frozen {
					if service.GetId() == name {
						suite.T().Logf("TRIAL %s: %s state=%s healthy=%t message=%q", when, name,
							service.GetState(), service.GetHealth().GetHealthy(), service.GetHealth().GetLastMessage())
					}
				}
			}
		}
	}

	suite.T().Logf("TRIAL pull before the freeze: nginx:1.26-alpine took %s", suite.pull(ctx, node.Name, "docker.io/library/nginx:1.26-alpine"))

	before := pids()
	suite.Require().Len(before, len(frozen), "%v", before)
	report("before")

	signal("-0", before)
	signal("-STOP", before)

	start := time.Now()

	for range 20 {
		time.Sleep(10 * time.Second)
		report("frozen for " + time.Since(start).Round(time.Second).String())
		suite.T().Logf("TRIAL PIDs %v", pids())
	}

	suite.T().Logf("TRIAL pull while frozen: nginx:1.27-alpine took %s", suite.pull(ctx, node.Name, "docker.io/library/nginx:1.27-alpine"))

	report("frozen for " + time.Since(start).Round(time.Second).String())
	after := pids()
	suite.T().Logf("TRIAL PIDs before %v, after %v", before, after)

	for _, name := range frozen {
		suite.Assert().NotZero(after[name], "%s does not run", name)
		suite.Assert().NotEqual(before[name], after[name], "%s was not replaced", name)
	}

	report("after the pull")
	suite.T().Logf("TRIAL PIDs at the end %v", pids())
	suite.T().Logf("TRIAL pull at the end: nginx:1.28-alpine took %s", suite.pull(ctx, node.Name, "docker.io/library/nginx:1.28-alpine"))
}

// pull starts a pod with an image the node does not have, and returns how long the pull took.
func (suite *FreezeTrialSuite) pull(ctx context.Context, node, image string) string {
	pods := suite.Clientset.CoreV1().Pods("kube-system")

	name := "pull-" + strings.NewReplacer("/", "-", ":", "-", ".", "-").Replace(image)

	_, err := pods.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1.PodSpec{
			NodeName:   node,
			Containers: []corev1.Container{{Name: "pull", Image: image}},
		},
	}, metav1.CreateOptions{})
	suite.Require().NoError(err)

	defer pods.Delete(ctx, name, metav1.DeleteOptions{}) //nolint:errcheck

	start := time.Now()

	for time.Since(start) < 10*time.Minute {
		pod, err := pods.Get(ctx, name, metav1.GetOptions{})
		suite.Require().NoError(err)

		if pod.Status.Phase == corev1.PodRunning {
			return time.Since(start).Round(time.Second).String()
		}

		time.Sleep(time.Second)
	}

	return "more than 10m"
}

func init() {
	allSuites = append(allSuites, new(FreezeTrialSuite))
}
