// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Command runner executes the scenarios of tests/scenarios on a live cluster.
//
// A scenario file describes a cluster, reference workloads, steps in the
// terms of an operator, faults from the fault library, invariants that must
// hold for the whole run and checks at the end. The runner creates the
// cluster with the QEMU provisioner of talosctl, or attaches to an existing
// one, runs the steps while it probes the cluster, and writes a verdict in
// the format of the test reports on heimdallos.github.io together with an
// asciinema recording of the session.
//
//	runner run -scenario tests/scenarios/etcd/member-loss.yaml -out _out/scenarios ...
//	runner loop -scenarios tests/scenarios -attach stand.yaml -out /var/lib/scenarios
//	runner validate tests/scenarios
//	runner merge -inventory tests/inventory/inventory.yaml -out report.json _out/*/verdict.json
//
// See tests/scenarios/runner/README.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"
)

func main() {
	os.Exit(run())
}

// run runs a subcommand and returns the exit status, so that the deferred
// cancel runs before the process exits.
func run() int {
	if len(os.Args) < 2 {
		usage()

		return 2
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var err error

	switch os.Args[1] {
	case "run":
		err = cmdRun(ctx, os.Args[2:])
	case "loop":
		err = cmdLoop(ctx, os.Args[2:])
	case "validate":
		err = cmdValidate(os.Args[2:])
	case "merge":
		err = cmdMerge(os.Args[2:])
	default:
		usage()

		return 2
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "runner:", err)

		return 1
	}

	return 0
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage: runner run|loop|validate|merge [flags]

  run       run one scenario and write its verdict
  loop      attach to a long-lived cluster and run attachable scenarios one after another
  validate  check every scenario file under a directory
  merge     combine verdict.json files into one report

Run "runner <command> -h" for the flags of a command.`)
}

func parseOptions(fs *flag.FlagSet, args []string) (*Options, error) {
	o := &Options{Versions: map[string]string{}}

	fs.StringVar(&o.Talosctl, "talosctl", "talosctl", "talosctl binary")
	fs.StringVar(&o.OutDir, "out", "_out/scenarios", "directory for verdicts, recordings and logs; each scenario gets a subdirectory")
	fs.StringVar(&o.StateDir, "state", "/var/lib/heimdall-scenarios/clusters", "state directory of the QEMU provisioner")
	fs.StringVar(&o.Attach, "attach", "", "attach file of an existing cluster; without it the runner creates a QEMU cluster")
	fs.StringVar(&o.Registry, "registry", "", "plain-HTTP registry on the cluster bridge, host:port, that the nodes pull the installer from")
	fs.StringVar(&o.InstallerRepo, "installer", "ghcr.io/heimdallos/installer", "installer image repository, without the tag")
	latest := fs.String("version-latest", "", "tag that scenarios call latest")
	previous := fs.String("version-previous", "", "tag that scenarios call previous")
	fs.StringVar(&o.ArtifactsDir, "artifacts", "_out/scenario-artifacts", "directory with <tag>/vmlinuz-amd64 and <tag>/initramfs-amd64.xz for each version")
	fs.StringVar(&o.CNIBundle, "cni-bundle", "_out/talosctl-cni-bundle-amd64.tar.gz", "CNI bundle for the QEMU provisioner, a path or a URL")
	fs.StringVar(&o.CIDR, "cidr", "172.20.10.0/24", "network of the QEMU cluster")
	fs.StringVar(&o.ClusterName, "cluster-name", "", "name of the QEMU cluster; derived from the scenario ID by default")
	fs.StringVar(&o.CPUs, "cpus", "2", "CPUs of each node")
	fs.IntVar(&o.MemoryCP, "memory-controlplane", 3072, "memory of each control plane node, MiB")
	fs.IntVar(&o.MemoryWorker, "memory-worker", 2048, "memory of each worker node, MiB")
	fs.IntVar(&o.DiskMiB, "disk", 10240, "system disk of each node, MiB")
	fs.BoolVar(&o.KeepCluster, "keep-cluster", false, "do not destroy the QEMU cluster at the end")
	fs.DurationVar(&o.LockWait, "lock-wait", 30*time.Minute, "how long to wait for another scenario run to release an attached cluster")
	fs.StringVar(&o.Repository, "repository", "HeimdallOS/heimdall", "repository the commit belongs to")
	fs.StringVar(&o.Commit, "commit", os.Getenv("GITHUB_SHA"), "full SHA of the commit the scenarios come from")
	fs.StringVar(&o.RunURL, "run-url", "", "URL of the CI job, linked from the verdict")

	if err := fs.Parse(args); err != nil {
		return nil, fmt.Errorf("parsing the flags: %w", err)
	}

	o.Versions["latest"], o.Versions["previous"] = *latest, *previous

	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(o.Commit) {
		return nil, fmt.Errorf("-commit must be the full SHA of the commit, got %q", o.Commit)
	}

	return o, nil
}

func clusterName(id string) string {
	return "scn-" + truncate(strings.ReplaceAll(id, ".", "-"), 24)
}

func cmdRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	path := fs.String("scenario", "", "scenario file")

	o, err := parseOptions(fs, args)
	if err != nil {
		return err
	}

	if *path == "" {
		return fmt.Errorf("pass the scenario file with -scenario")
	}

	sc, err := LoadScenario(*path)
	if err != nil {
		return err
	}

	v, err := runOne(ctx, sc, *o)
	if err != nil {
		return err
	}

	if v.Verdict != "pass" {
		return fmt.Errorf("scenario %s: %s", sc.ID, v.Verdict)
	}

	return nil
}

func runOne(ctx context.Context, sc *Scenario, o Options) (*Verdict, error) {
	if o.ClusterName == "" {
		o.ClusterName = clusterName(sc.ID)
	}

	r, err := newRun(sc, o)
	if err != nil {
		return nil, err
	}

	runCtx, cancel := context.WithTimeout(ctx, sc.Duration.Duration+45*time.Minute)
	defer cancel()

	v := r.Execute(runCtx)

	if err := v.write(r.outDir, o); err != nil {
		return v, fmt.Errorf("cannot write the verdict: %w", err)
	}

	fmt.Printf("%s: %s (%s)\n", sc.ID, v.Verdict, r.outDir)

	return v, nil
}

// cmdLoop runs attachable scenarios on a long-lived cluster, one at a time,
// in random order, until it is stopped or has run -iterations scenarios.
func cmdLoop(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("loop", flag.ExitOnError)
	dir := fs.String("scenarios", "tests/scenarios", "directory with scenario files")
	sel := fs.String("select", "", "run only scenarios whose ID matches this regular expression")
	pause := fs.Duration("pause", 10*time.Minute, "pause between two scenarios")
	iterations := fs.Int("iterations", 0, "stop after this many scenarios; 0 runs until stopped")

	o, err := parseOptions(fs, args)
	if err != nil {
		return err
	}

	if o.Attach == "" {
		return fmt.Errorf("loop runs on an existing cluster; pass its attach file with -attach")
	}

	all, err := LoadScenarios(*dir)
	if err != nil {
		return err
	}

	re, err := regexp.Compile(*sel)
	if err != nil {
		return fmt.Errorf("-select: %w", err)
	}

	var pool []*Scenario

	for _, sc := range all {
		if sc.Attachable && re.MatchString(sc.ID) {
			pool = append(pool, sc)
		}
	}

	if len(pool) == 0 {
		return fmt.Errorf("no attachable scenario under %s matches %q", *dir, *sel)
	}

	base := o.OutDir

	for i := 0; *iterations == 0 || i < *iterations; i++ {
		sc := pool[rand.IntN(len(pool))] //nolint:gosec // picking a scenario needs no secure randomness

		run := *o
		run.OutDir = fmt.Sprintf("%s/%s-%03d", base, time.Now().UTC().Format("20060102T150405"), i)

		if _, err := runOne(ctx, sc, run); err != nil {
			fmt.Fprintln(os.Stderr, "runner:", err)
		}

		if err := sleep(ctx, *pause); err != nil {
			return nil //nolint:nilerr // stopped by a signal
		}
	}

	return nil
}

func cmdValidate(args []string) error {
	dir := "tests/scenarios"
	if len(args) > 0 {
		dir = args[0]
	}

	all, err := LoadScenarios(dir)
	if err != nil {
		return err
	}

	for _, sc := range all {
		fmt.Printf("%-32s %-10s %-6s %s\n", sc.ID, sc.Topology, sc.Duration, sc.Title)
	}

	fmt.Printf("%d scenarios are valid\n", len(all))

	return nil
}

func cmdMerge(args []string) error {
	fs := flag.NewFlagSet("merge", flag.ExitOnError)
	inventory := fs.String("inventory", "tests/inventory/inventory.yaml", "feature inventory, for the share verified live")
	out := fs.String("out", "scenario-report.json", "merged report")
	title := fs.String("title", "Scenario tests", "title of the merged report")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing the flags: %w", err)
	}

	if fs.NArg() == 0 {
		return fmt.Errorf("name the verdict.json files to merge")
	}

	return Merge(fs.Args(), *inventory, *out, *title)
}
