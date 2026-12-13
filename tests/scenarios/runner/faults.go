// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// faultType is one kind of fault from the library in the scenario catalog.
type faultType struct {
	// needsQEMU is set for faults that act on the QEMU machines or on the
	// bridge of the cluster network from this host.
	needsQEMU bool
	// reboots is set for faults after which the target nodes boot again.
	reboots bool
	inject  func(ctx context.Context, r *Run, f *activeFault) error
	revert  func(ctx context.Context, r *Run, f *activeFault) error
}

// activeFault is a fault applied to the cluster.
type activeFault struct {
	Fault
	targets []*Node
	peers   []*Node
	table   string
	since   time.Time
}

var faultTypes = map[string]faultType{
	"power.kill-node": {
		needsQEMU: true, reboots: true,
		inject: func(ctx context.Context, r *Run, f *activeFault) error {
			for _, n := range f.targets {
				r.rec.Say("Pulling the power cord of %s (%s)", n.Alias, n.IP)

				if err := r.cl.power(ctx, n, "poweroff"); err != nil {
					return err
				}
			}

			return nil
		},
		revert: func(ctx context.Context, r *Run, f *activeFault) error {
			for _, n := range f.targets {
				r.rec.Say("Switching %s on again", n.Alias)

				if err := r.cl.power(ctx, n, "poweron"); err != nil {
					return err
				}
			}

			return nil
		},
	},
	"net.partition": {
		needsQEMU: true,
		inject: func(ctx context.Context, r *Run, f *activeFault) error {
			a, b := IPs(f.targets), IPs(f.peers)
			r.rec.Say("Cutting the network between %s and %s", aliasList(f.targets), aliasList(f.peers))

			return r.nftTable(ctx, f, fmt.Sprintf(
				"ip saddr { %[1]s } ip daddr { %[2]s } counter drop\n    ip saddr { %[2]s } ip daddr { %[1]s } counter drop",
				strings.Join(a, ", "), strings.Join(b, ", ")))
		},
		revert: dropNftTable,
	},
	"net.inbound-blocked": {
		// A node behind NAT: it can open connections to the other nodes and
		// gets the answers, but no other node can open a connection to it.
		needsQEMU: true,
		inject: func(ctx context.Context, r *Run, f *activeFault) error {
			r.rec.Say("Putting %s behind a stateful firewall that drops connections opened towards it from %s",
				aliasList(f.targets), aliasList(f.peers))

			if _, err := r.rec.Run(ctx, time.Minute, "modprobe", "nf_conntrack_bridge"); err != nil {
				return fmt.Errorf("connection tracking on the bridge is not available on this host: %w", err)
			}

			return r.nftTable(ctx, f, fmt.Sprintf(
				"ip saddr { %s } ip daddr { %s } ct state new counter drop",
				strings.Join(IPs(f.peers), ", "), strings.Join(IPs(f.targets), ", ")))
		},
		revert: dropNftTable,
	},
	"net.delay": {
		needsQEMU: true,
		inject: func(ctx context.Context, r *Run, f *activeFault) error {
			return r.netem(ctx, f, "delay", f.param("delay", "100ms"), f.param("jitter", "10ms"))
		},
		revert: func(ctx context.Context, r *Run, f *activeFault) error { return r.netemClear(ctx, f) },
	},
	"net.loss": {
		needsQEMU: true,
		inject: func(ctx context.Context, r *Run, f *activeFault) error {
			return r.netem(ctx, f, "loss", f.param("loss", "10%"))
		},
		revert: func(ctx context.Context, r *Run, f *activeFault) error { return r.netemClear(ctx, f) },
	},
	"disk.full": {
		inject: func(ctx context.Context, r *Run, f *activeFault) error {
			for _, n := range f.targets {
				leave := f.param("leave-mib", "100")
				r.rec.Say("Filling the EPHEMERAL volume (/var) of %s until %s MiB are left", n.Alias, leave)

				script := fmt.Sprintf(`set -e
df -m /host/var
avail=$(df -m /host/var | awk 'NR==2 {print $4}')
size=$((avail - %s))
if [ "$size" -le 0 ]; then echo "the volume is already full"; exit 0; fi
fallocate -l "${size}M" /host/var/%s || dd if=/dev/zero of=/host/var/%s bs=1M count="$size" 2>/dev/null || true
df -m /host/var`, leave, r.fillFile(), r.fillFile())

				if _, err := r.nodePod(ctx, n, f.ID, script, 10*time.Minute); err != nil {
					return err
				}
			}

			return nil
		},
		revert: func(ctx context.Context, r *Run, f *activeFault) error {
			for _, n := range f.targets {
				r.rec.Say("Deleting the file that filled the disk of %s", n.Alias)

				if _, err := r.nodePod(ctx, n, f.ID+"-cleanup", fmt.Sprintf("rm -f /host/var/%s; df -m /host/var", r.fillFile()), 10*time.Minute); err != nil {
					return err
				}
			}

			return nil
		},
	},
	"time.skew": {
		inject: func(ctx context.Context, r *Run, f *activeFault) error {
			return r.skewClock(ctx, f, 1)
		},
		revert: func(ctx context.Context, r *Run, f *activeFault) error {
			return r.skewClock(ctx, f, -1)
		},
	},
	"proc.crash": {
		inject: func(ctx context.Context, r *Run, f *activeFault) error {
			proc := f.param("process", "etcd")

			for _, n := range f.targets {
				r.rec.Say("Killing %s on %s with SIGKILL", proc, n.Alias)

				if _, err := r.nodePod(ctx, n, f.ID, fmt.Sprintf("pkill -9 -x %s && echo killed %s || { echo no %s process; exit 1; }", proc, proc, proc), 5*time.Minute); err != nil {
					return err
				}
			}

			return nil
		},
	},
}

func (f *activeFault) param(name, def string) string {
	if v, ok := f.Params[name]; ok && v != "" {
		return v
	}

	return def
}

func aliasList(nodes []*Node) string {
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.Alias)
	}

	return strings.Join(out, ", ")
}

func (r *Run) fillFile() string { return "heimdall-scenario-fill-" + r.id }

var nftName = regexp.MustCompile(`[^a-zA-Z0-9_]`)

// nftTable installs a bridge-family nftables table with the given rules in its
// forward chain. Bridge rules see the traffic between the QEMU machines on the
// cluster bridge, and not the traffic between this host and the machines.
func (r *Run) nftTable(ctx context.Context, f *activeFault, rules string) error {
	f.table = nftName.ReplaceAllString("heimdall_"+r.id+"_"+f.ID, "_")

	ruleset := fmt.Sprintf(`table bridge %s {
  chain forward {
    type filter hook forward priority -10; policy accept;
    %s
  }
}
`, f.table, rules)

	file, err := r.writeWork(f.table+".nft", ruleset)
	if err != nil {
		return err
	}

	r.rec.Note("%s", strings.TrimSpace(ruleset))

	_, err = r.rec.Run(ctx, time.Minute, "nft", "-f", file)

	return err
}

func dropNftTable(ctx context.Context, r *Run, f *activeFault) error {
	if f.table == "" {
		return nil
	}

	r.rec.Say("Restoring the network")

	_, err := r.rec.Run(ctx, time.Minute, "nft", "delete", "table", "bridge", f.table)
	if err == nil {
		f.table = ""
	}

	return err
}

var nftCounter = regexp.MustCompile(`counter packets (\d+)`)

// nftHits returns how many packets the rules of a fault have dropped.
func nftHits(ctx context.Context, table string) (int, error) {
	out, err := Quiet(ctx, 30*time.Second, "nft", "list", "table", "bridge", table)
	if err != nil {
		return 0, err
	}

	total := 0

	for _, m := range nftCounter.FindAllStringSubmatch(out, -1) {
		v, _ := strconv.Atoi(m[1]) //nolint:errcheck
		total += v
	}

	return total, nil
}

// tapOf finds the tap device of a node on the cluster bridge from its MAC address.
func (r *Run) tapOf(ctx context.Context, n *Node) (string, error) {
	_, _ = Quiet(ctx, 10*time.Second, "ping", "-c", "1", "-W", "1", n.IP) //nolint:errcheck

	neigh, err := Quiet(ctx, 10*time.Second, "ip", "neigh", "show", n.IP)
	if err != nil {
		return "", err
	}

	fields := strings.Fields(neigh)
	mac := ""

	for i, fld := range fields {
		if fld == "lladdr" && i+1 < len(fields) {
			mac = fields[i+1]
		}
	}

	if mac == "" {
		return "", fmt.Errorf("cannot find the MAC address of %s (%s)", n.Alias, n.IP)
	}

	fdb, err := Quiet(ctx, 10*time.Second, "bridge", "fdb", "show")
	if err != nil {
		return "", err
	}

	for line := range strings.SplitSeq(fdb, "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 && strings.EqualFold(f[0], mac) && f[1] == "dev" && strings.HasPrefix(f[2], "tap") {
			return f[2], nil
		}
	}

	return "", fmt.Errorf("cannot find the tap device of %s (MAC %s) on the bridge", n.Alias, mac)
}

func (r *Run) netem(ctx context.Context, f *activeFault, args ...string) error {
	for _, n := range f.targets {
		tap, err := r.tapOf(ctx, n)
		if err != nil {
			return err
		}

		r.rec.Say("Degrading the link of %s: %s", n.Alias, strings.Join(args, " "))

		if _, err := r.rec.Run(ctx, time.Minute, "tc", append([]string{"qdisc", "replace", "dev", tap, "root", "netem"}, args...)...); err != nil {
			return err
		}
	}

	return nil
}

func (r *Run) netemClear(ctx context.Context, f *activeFault) error {
	for _, n := range f.targets {
		tap, err := r.tapOf(ctx, n)
		if err != nil {
			return err
		}

		if _, err := r.rec.Run(ctx, time.Minute, "tc", "qdisc", "del", "dev", tap, "root"); err != nil {
			return err
		}
	}

	return nil
}

func (r *Run) skewClock(ctx context.Context, f *activeFault, sign int) error {
	offset, err := time.ParseDuration(f.param("offset", "1h"))
	if err != nil {
		return fmt.Errorf("fault %s: offset: %w", f.ID, err)
	}

	secs := int(offset.Seconds()) * sign

	for _, n := range f.targets {
		r.rec.Say("Moving the clock of %s by %+ds", n.Alias, secs)

		if _, err := r.nodePod(ctx, n, f.ID, fmt.Sprintf("date; date -s @$(( $(date +%%s) + %d )); date", secs), 5*time.Minute); err != nil {
			return err
		}
	}

	return nil
}

// inject applies a fault and, when it has a duration, schedules its revert.
func (r *Run) inject(ctx context.Context, id string) error {
	f, err := r.resolveFault(ctx, id)
	if err != nil {
		return err
	}

	ft := faultTypes[f.Type]

	if ft.needsQEMU && !r.cl.QEMU {
		return fmt.Errorf("fault %s (%s): %w", f.ID, f.Type, errNotQEMU)
	}

	for _, n := range f.targets {
		r.touch(n.Alias, "fault")

		if ft.reboots {
			r.touch(n.Alias, "reboot")
		}
	}

	f.since = time.Now()

	r.mu.Lock()
	r.active[id] = f
	r.mu.Unlock()

	r.event("fault", "injected %s (%s) on %s", f.ID, f.Type, aliasList(f.targets))

	if err := ft.inject(ctx, r, f); err != nil {
		return fmt.Errorf("cannot inject fault %s (%s): %w", f.ID, f.Type, err)
	}

	if f.Duration.Duration > 0 && ft.revert != nil {
		r.rec.Say("The fault %s stays for %s", f.ID, f.Duration)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(f.Duration.Duration):
		}

		return r.revert(ctx, id)
	}

	return nil
}

func (r *Run) revert(ctx context.Context, id string) error {
	r.mu.Lock()
	f, ok := r.active[id]
	delete(r.active, id)
	r.mu.Unlock()

	if !ok {
		return fmt.Errorf("fault %s is not active, so it cannot be reverted", id)
	}

	ft := faultTypes[f.Type]
	if ft.revert == nil {
		return nil
	}

	if err := ft.revert(ctx, r, f); err != nil {
		return fmt.Errorf("cannot revert fault %s (%s): %w", f.ID, f.Type, err)
	}

	r.event("fault", "reverted %s after %s", f.ID, time.Since(f.since).Round(time.Second))

	return nil
}

// revertAll reverts every fault still active, so that a failed run does not
// leave a cluster partitioned or a disk full.
func (r *Run) revertAll(ctx context.Context) {
	r.mu.Lock()
	ids := make([]string, 0, len(r.active))

	for id := range r.active {
		ids = append(ids, id)
	}
	r.mu.Unlock()

	for _, id := range ids {
		if err := r.revert(ctx, id); err != nil {
			r.rec.Note("%v", err)
		}
	}
}

func (r *Run) resolveFault(ctx context.Context, id string) (*activeFault, error) {
	for _, f := range r.sc.Faults {
		if f.ID != id {
			continue
		}

		targets, err := r.resolveNodes(ctx, f.Targets)
		if err != nil {
			return nil, fmt.Errorf("fault %s: %w", id, err)
		}

		peers := []*Node{}

		if len(f.Peers) > 0 {
			if peers, err = r.resolveNodes(ctx, f.Peers); err != nil {
				return nil, fmt.Errorf("fault %s: %w", id, err)
			}
		} else {
			for _, n := range r.cl.Nodes {
				if !containsNode(targets, n) {
					peers = append(peers, n)
				}
			}
		}

		return &activeFault{Fault: f, targets: targets, peers: peers}, nil
	}

	return nil, fmt.Errorf("no fault with id %q", id)
}

func containsNode(nodes []*Node, n *Node) bool {
	for _, x := range nodes {
		if x == n {
			return true
		}
	}

	return false
}

// wipeDisk replaces the system disk of a powered-off QEMU node with an empty
// one of the same size, as if the disk had been swapped.
func (r *Run) wipeDisk(n *Node) error {
	path := r.cl.diskPath(n)

	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("cannot find the disk of %s: %w", n.Alias, err)
	}

	r.rec.Say("Replacing the system disk of %s with an empty disk of %d MiB", n.Alias, st.Size()>>20)

	if err := os.Truncate(path, 0); err != nil {
		return fmt.Errorf("emptying the disk of %s: %w", n.Alias, err)
	}

	if err := os.Truncate(path, st.Size()); err != nil {
		return fmt.Errorf("resizing the disk of %s: %w", n.Alias, err)
	}

	return nil
}
