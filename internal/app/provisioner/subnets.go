// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provisioner

import (
	"fmt"
	"net/netip"
)

// CheckSubnets returns an error that names the value when an address range can't be used.
func (o Options) CheckSubnets() error {
	pods, err := parseSubnet("podSubnet", o.PodSubnet)
	if err != nil {
		return err
	}

	services, err := parseSubnet("serviceSubnet", o.ServiceSubnet)
	if err != nil {
		return err
	}

	if pods.Overlaps(services) {
		return fmt.Errorf("podSubnet %s and serviceSubnet %s overlap", pods, services)
	}

	return nil
}

// checkAround returns an error when an address range covers the Service that the machines reach
// their own cluster by. A cluster around them that uses the same ranges is the usual reason.
func (o Options) checkAround(service string) error {
	address, err := netip.ParseAddr(service)
	if err != nil {
		return fmt.Errorf("reading the address of Service %s: %w", o.Name, err)
	}

	for name, value := range map[string]string{"podSubnet": o.PodSubnet, "serviceSubnet": o.ServiceSubnet} {
		subnet, err := parseSubnet(name, value)
		if err != nil {
			return err
		}

		if subnet.Contains(address) {
			return fmt.Errorf("%s %s contains %s, an address of the cluster around the machines: order the cluster with another range",
				name, value, service)
		}
	}

	return nil
}

func parseSubnet(name, value string) (netip.Prefix, error) {
	subnet, err := netip.ParsePrefix(value)
	if err != nil {
		return subnet, fmt.Errorf("%s %q is not an address range such as 10.42.0.0/16: %w", name, value, err)
	}

	if subnet != subnet.Masked() {
		return subnet, fmt.Errorf("%s %s does not begin at the start of its range, which is %s", name, value, subnet.Masked())
	}

	return subnet, nil
}
