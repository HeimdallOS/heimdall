// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package constants

import "strconv"

// DiscoveryServicePort is the TCP port of the discovery service that runs on the
// control plane nodes of a cluster (the in-cluster discovery service).
const DiscoveryServicePort = 3000

const (
	// DiscoverydServiceID is the ID of the system service that runs the in-cluster
	// discovery service on control plane nodes.
	DiscoverydServiceID = "discoveryd"

	// DiscoverydUserID is the user ID of discoveryd.
	DiscoverydUserID = 52

	// DiscoverydRuntimePath is the tmpfs directory machined writes the certificate
	// and key of discoveryd to. Only the discoveryd user can read it.
	DiscoverydRuntimePath = SystemRunPath + "/discoveryd"

	// DiscoverydCertFilename is the name of the certificate file of discoveryd in
	// DiscoverydRuntimePath.
	DiscoverydCertFilename = "tls.crt"

	// DiscoverydKeyFilename is the name of the private key file of discoveryd in
	// DiscoverydRuntimePath.
	DiscoverydKeyFilename = "tls.key"

	// DiscoverydDataPath is the directory on the EPHEMERAL volume that discoveryd
	// saves the snapshot of its state to.
	DiscoverydDataPath = "/var/lib/discoveryd"

	// DiscoverydSnapshotFilename is the name of the state snapshot in DiscoverydDataPath.
	DiscoverydSnapshotFilename = "state.json"

	// CgroupDiscoveryd is the cgroup name for discoveryd.
	CgroupDiscoveryd = CgroupSystem + "/discoveryd"

	// CgroupDiscoverydReservedMemory is the hard memory protection for discoveryd.
	CgroupDiscoverydReservedMemory = 16 * 1024 * 1024

	// CgroupDiscoverydMaxMemory is the hard memory limit for discoveryd.
	CgroupDiscoverydMaxMemory = 128 * 1024 * 1024

	// CgroupDiscoverydMillicores is the CPU weight for discoveryd.
	CgroupDiscoverydMillicores = 250

	// DiscoverydMaxProcs is the maximum number of GOMAXPROCS for discoveryd.
	DiscoverydMaxProcs = 2
)

// EnvDiscoverydGomemlimit is the environment variable that sets GOMEMLIMIT for discoveryd.
func EnvDiscoverydGomemlimit() string {
	return "GOMEMLIMIT=" + strconv.Itoa(CgroupDiscoverydMaxMemory/5*4)
}
