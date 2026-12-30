// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package collector

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"regexp"
	"strings"

	"github.com/prometheus/procfs"
	"github.com/prometheus/procfs/sysfs"
)

func (c *Collector) collectTraffic(e emitter) error {
	devices, err := c.proc.NetDev()
	if err != nil {
		return fmt.Errorf("reading the traffic of the interfaces: %w", err)
	}

	for _, d := range devices {
		for _, m := range []struct {
			name  string
			value uint64
		}{
			{"receive_bytes", d.RxBytes},
			{"receive_packets", d.RxPackets},
			{"receive_errs", d.RxErrors},
			{"receive_drop", d.RxDropped},
			{"receive_fifo", d.RxFIFO},
			{"receive_frame", d.RxFrame},
			{"receive_compressed", d.RxCompressed},
			{"receive_multicast", d.RxMulticast},
			{"transmit_bytes", d.TxBytes},
			{"transmit_packets", d.TxPackets},
			{"transmit_errs", d.TxErrors},
			{"transmit_drop", d.TxDropped},
			{"transmit_fifo", d.TxFIFO},
			{"transmit_colls", d.TxCollisions},
			{"transmit_carrier", d.TxCarrier},
			{"transmit_compressed", d.TxCompressed},
		} {
			e.counter("network_"+m.name+"_total", "Counter "+m.name+" of the interface.", float64(m.value), "device", d.Name)
		}
	}

	return nil
}

func (c *Collector) collectInterfaces(e emitter) error {
	devices, err := c.sys.NetClassDevices()
	if err != nil {
		return fmt.Errorf("listing the interfaces: %w", err)
	}

	for _, device := range devices {
		iface, err := c.sys.NetClassByIface(device)

		switch {
		case errors.Is(err, fs.ErrNotExist): // removed since the directory was listed, as with the interface of a pod
			continue
		case err != nil:
			return fmt.Errorf("reading the interface %s: %w", device, err)
		}

		emitInterface(e, iface)
	}

	return nil
}

func emitInterface(e emitter, iface *sysfs.NetClassIface) {
	up := 0.0
	if iface.OperState == "up" {
		up = 1
	}

	adminState := "unknown"

	if iface.Flags != nil {
		adminState = "down"

		if net.Flags(*iface.Flags)&net.FlagUp != 0 {
			adminState = "up"
		}
	}

	e.gauge("network_up", "Whether the operational state of the interface is up.", up, "device", iface.Name)
	e.gauge("network_info", "Properties of the interface that are no numbers. The value is always 1.", 1,
		"device", iface.Name,
		"address", iface.Address,
		"broadcast", iface.Broadcast,
		"duplex", iface.Duplex,
		"operstate", iface.OperState,
		"adminstate", adminState,
		"ifalias", iface.IfAlias,
	)

	for _, m := range []struct {
		send  func(name, help string, value float64, labels ...string)
		name  string
		value *int64
	}{
		{e.gauge, "address_assign_type", iface.AddrAssignType},
		{e.gauge, "carrier", iface.Carrier},
		{e.counter, "carrier_changes_total", iface.CarrierChanges},
		{e.counter, "carrier_up_changes_total", iface.CarrierUpCount},
		{e.counter, "carrier_down_changes_total", iface.CarrierDownCount},
		{e.gauge, "device_id", iface.DevID},
		{e.gauge, "dormant", iface.Dormant},
		{e.gauge, "flags", iface.Flags},
		{e.gauge, "iface_id", iface.IfIndex},
		{e.gauge, "iface_link", iface.IfLink},
		{e.gauge, "iface_link_mode", iface.LinkMode},
		{e.gauge, "mtu_bytes", iface.MTU},
		{e.gauge, "name_assign_type", iface.NameAssignType},
		{e.gauge, "net_dev_group", iface.NetDevGroup},
		{e.gauge, "transmit_queue_length", iface.TxQueueLen},
		{e.gauge, "protocol_type", iface.Type},
	} {
		if m.value != nil {
			m.send("network_"+m.name, "Property "+m.name+" of the interface.", float64(*m.value), "device", iface.Name)
		}
	}

	if iface.Speed != nil {
		const megabit = 1000 * 1000 / 8

		// -1 when the speed is not known; node-exporter reports it as well
		e.gauge("network_speed_bytes", "Speed of the interface in bytes per second.", float64(*iface.Speed*megabit), "device", iface.Name)
	}
}

// protocolFields are the fields that node-exporter reports by default.
var protocolFields = regexp.MustCompile(`^(.*_(InErrors|InErrs)|Ip_Forwarding|Ip(6|Ext)_(InOctets|OutOctets)|Icmp6?_(InMsgs|OutMsgs)|` +
	`TcpExt_(Listen.*|Syncookies.*|TCPSynRetrans|TCPTimeouts|TCPOFOQueue|TCPRcvQDrop)|` +
	`Tcp_(ActiveOpens|InSegs|OutSegs|OutRsts|PassiveOpens|RetransSegs|CurrEstab)|` +
	`Udp6?_(InDatagrams|OutDatagrams|NoPorts|RcvbufErrors|SndbufErrors))$`)

func (c *Collector) collectProtocols(e emitter) error {
	emit := func(protocol, field, value string) error {
		name := protocol + "_" + field
		if !protocolFields.MatchString(name) {
			return nil
		}

		number, err := parseNumber(value)
		if err != nil {
			return err
		}

		e.untyped("netstat_"+name, "Statistic "+field+" of the protocol "+protocol+".", number)

		return nil
	}

	for _, name := range []string{"net/netstat", "net/snmp"} {
		if err := eachProtocolField(c.procFile(name), emit); err != nil {
			return err
		}
	}

	err := eachLine(c.procFile("net/snmp6"), func(fields []string) error {
		// Ip6InOctets 123
		protocol, field, ok := strings.Cut(fields[0], "6")
		if !ok || len(fields) != 2 {
			return nil
		}

		return emit(protocol+"6", field, fields[1])
	})
	if errors.Is(err, fs.ErrNotExist) { // IPv6 is switched off
		return nil
	}

	return err
}

// eachProtocolField reads a file with pairs of lines, the first with the names and the second with the values:
//
//	Udp: InDatagrams NoPorts
//	Udp: 1234 5
func eachProtocolField(path string, f func(protocol, field, value string) error) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening a file of the kernel: %w", err)
	}

	defer file.Close() //nolint:errcheck

	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		names := strings.Fields(scanner.Text())

		if !scanner.Scan() {
			break
		}

		values := strings.Fields(scanner.Text())

		if len(names) == 0 || len(names) != len(values) || names[0] != values[0] {
			return fmt.Errorf("%s: names and values do not match", path)
		}

		for i := 1; i < len(names); i++ {
			if err = f(strings.TrimSuffix(names[0], ":"), names[i], values[i]); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}
	}

	if err = scanner.Err(); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}

	return nil
}

func (c *Collector) collectSockets(e emitter) error {
	v4, err := c.proc.NetSockstat()
	if err != nil {
		return fmt.Errorf("reading the IPv4 sockets: %w", err)
	}

	if v4.Used != nil {
		e.gauge("sockstat_sockets_used", "Sockets in use.", float64(*v4.Used))
	}

	emitSockets(e, v4)

	v6, err := c.proc.NetSockstat6()

	switch {
	case errors.Is(err, fs.ErrNotExist): // IPv6 is switched off
		return nil
	case err != nil:
		return fmt.Errorf("reading the IPv6 sockets: %w", err)
	}

	emitSockets(e, v6)

	return nil
}

func emitSockets(e emitter, stat *procfs.NetSockstat) {
	for _, p := range stat.Protocols {
		var memBytes *int

		if p.Mem != nil {
			size := *p.Mem * os.Getpagesize()
			memBytes = &size
		}

		for _, m := range []struct {
			name  string
			value *int
		}{
			{"inuse", &p.InUse},
			{"orphan", p.Orphan},
			{"tw", p.TW},
			{"alloc", p.Alloc},
			{"mem", p.Mem},
			{"mem_bytes", memBytes},
			{"memory", p.Memory},
		} {
			if m.value != nil {
				e.gauge("sockstat_"+p.Protocol+"_"+m.name, "Field "+m.name+" of the "+p.Protocol+" sockets.", float64(*m.value))
			}
		}
	}
}

func (c *Collector) collectConntrack(e emitter) error {
	for _, m := range []struct{ file, name, help string }{
		{"nf_conntrack_count", "nf_conntrack_entries", "Entries in the connection tracking table."},
		{"nf_conntrack_max", "nf_conntrack_entries_limit", "Size of the connection tracking table."},
	} {
		err := eachLine(c.procFile("sys/net/netfilter/"+m.file), func(fields []string) error {
			value, err := parseNumber(fields[0])
			if err != nil {
				return err
			}

			e.gauge(m.name, m.help, value)

			return nil
		})

		switch {
		case errors.Is(err, fs.ErrNotExist): // connection tracking is not in use
			return nil
		case err != nil:
			return err
		}
	}

	cpus, err := c.proc.ConntrackStat()

	switch {
	case errors.Is(err, fs.ErrNotExist): // the kernel is built without this file
		return nil
	case err != nil:
		return fmt.Errorf("reading the connection tracking statistics: %w", err)
	}

	var total procfs.ConntrackStatEntry

	for _, cpu := range cpus {
		total.Found += cpu.Found
		total.Invalid += cpu.Invalid
		total.Ignore += cpu.Ignore
		total.Insert += cpu.Insert
		total.InsertFailed += cpu.InsertFailed
		total.Drop += cpu.Drop
		total.EarlyDrop += cpu.EarlyDrop
		total.SearchRestart += cpu.SearchRestart
	}

	for _, m := range []struct {
		name  string
		value uint64
	}{
		{"found", total.Found},
		{"invalid", total.Invalid},
		{"ignore", total.Ignore},
		{"insert", total.Insert},
		{"insert_failed", total.InsertFailed},
		{"drop", total.Drop},
		{"early_drop", total.EarlyDrop},
		{"search_restart", total.SearchRestart},
	} {
		// counters, but node-exporter calls them gauges
		e.gauge("nf_conntrack_stat_"+m.name, "Connection tracking statistic "+m.name+" of all CPUs.", float64(m.value))
	}

	return nil
}
