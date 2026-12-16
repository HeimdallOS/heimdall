# Design 0002: run the discovery service inside the cluster

Status: implemented
Tracking: HeimdallOS/heimdall#19, HeimdallOS/heimdall#25

## Summary

A new HeimdallOS cluster finds its own nodes through a discovery service that runs on its control plane, instead of through the hosted service at `discovery.talos.dev`.
Every control plane node runs the HeimdallOS discovery service as a system service started by machined.
The service presents a certificate issued from the machine CA, which every node already trusts, so no node needs extra configuration.
The default discovery endpoint of a generated configuration is the host of the cluster endpoint on port 3000, and every node registers with every control plane instance, so the loss of one control plane node does not hide any member of the cluster.
An endpoint that the user sets keeps working as before.

## Why

Nodes use the discovery service to build the member list (`talosctl get members`), to find the public addresses of each other and to set up KubeSpan, the WireGuard mesh between nodes.
Talos sends this traffic to `discovery.talos.dev`, a service run by Sidero Labs, whose server code is under the Business Source License.
A cluster that uses it depends on a third party on the internet: it cannot discover its nodes in an air-gapped network, and it tells an outside party its cluster ID and the public addresses of its nodes.
The node records are encrypted with a key derived from the cluster secret, so the hosted service cannot read them, but the dependency and the metadata remain.

HeimdallOS/discovery-service is an Apache-2.0 server for the same protocol.
Today an operator has to deploy it somewhere, give it a certificate, distribute the CA and point every node at it.
`docs/talos-in-cluster.md` in that repository describes how to do this on plain Talos with a static pod; it works, and it was tested on a QEMU cluster of Talos v1.14.8, but it takes a CA, a script and a patch with a private key in it.
HeimdallOS can do all of this itself, because machined already holds the machine CA and knows the cluster endpoint.

## Goals

- A new cluster discovers its nodes without any connection to a service outside the cluster.
- No configuration beyond what `gen config` produces: no extra CA, no certificate to copy, no patch.
- Losing one control plane node, or restarting the service on it, does not remove any member from the view of the other nodes.
- Clusters that set their own endpoint, including `discovery.talos.dev`, keep working unchanged.
- The machine configuration format stays compatible with Talos: no new document kind is needed.

## Non-goals

- Serving discovery for other clusters. Each in-cluster service accepts only the cluster it belongs to.
- Replacing the Kubernetes discovery registry or changing the discovery protocol.
- Changing the behaviour of upstream Talos nodes. A Talos node in a HeimdallOS cluster needs the recipe from `docs/talos-in-cluster.md` to trust the in-cluster service.

## Design

### Where the service runs

Every control plane node runs `discoveryd`, a system service that machined starts in the same way as trustd: in its own container with a read-only root file system, in the host network namespace, under a dedicated user ID and without capabilities.
The code is the HeimdallOS/discovery-service Go module, compiled into the machined binary like the other system daemons, so the image carries no extra binary and the version is pinned in `go.mod`.
This requires discovery-service to export its server package, which today lives under `internal/`.

`discoveryd` listens on TCP port 3000 (`constants.DiscoveryServicePort`) on all addresses of the node.
It keeps the state in memory and writes a snapshot to the EPHEMERAL partition every minute, so a restart of the service or a reboot of the node does not empty it.
It accepts requests only for the cluster ID of its own cluster and rejects other cluster IDs with `PERMISSION_DENIED`, so a control plane node cannot be used as a public discovery service.
This needs a new option in discovery-service.

A control plane node runs `discoveryd` when one of its discovery service endpoints is the in-cluster endpoint: the host of the cluster endpoint on port 3000.
We chose to derive this from the endpoint instead of adding a switch to the machine configuration.
The endpoint already says where the nodes look for the service, so a user who points the nodes elsewhere stops the in-cluster service with the same change, and no new document kind makes a HeimdallOS configuration invalid for Talos.

### Certificate

`secrets.DiscoveryServiceController` issues the server certificate on control plane nodes and stores it in the `DiscoveryServiceCertificates` resource in the `secrets` namespace.
The certificate is signed by the machine CA (`machine.ca`), the CA that already signs the certificates of the machine API.
It is valid for the names and addresses of the node, the same list as the machine API certificate, plus the host of the cluster endpoint.
The controller issues a new certificate when an address of the node changes, when the time is synchronized and when half of the validity period has passed, as the trustd controller does.

machined writes the certificate and key into a directory on tmpfs that only the `discoveryd` user can read.
The service reloads the files when they change, so a renewal does not restart it.
The key of the machine CA never leaves machined, and worker nodes, which do not have it, do not issue anything.

### Trust on the client side

The discovery client on every node verifies the server with the roots the node already trusts (the system bundle and `TrustedRootsConfig`) plus the accepted machine CAs.
Every node has the machine CA certificate in its configuration, worker nodes included, so a certificate issued by a control plane node is trusted on every node of the cluster without extra configuration.
The machine CAs are part of the client settings, so a rotation of the machine CA recreates the discovery clients with the new trust.
Adding the machine CA does not weaken the check for other endpoints: only control plane nodes of this cluster hold its key.

### Defaults in generated configuration

`talosctl gen config --in-cluster-discovery` writes the in-cluster endpoint, for example `https://10.5.0.50:3000/` for the cluster endpoint `https://10.5.0.50:6443`.
For the version contract of Talos 1.14 and later the endpoint goes into the `DiscoveryServiceConfig` document named `default`; for older contracts it goes into `cluster.discovery.registries.service.endpoint`.
This is the default of `gen config` and `talosctl cluster create`. Since HeimdallOS/heimdall#28 there is no default hosted endpoint, so `--in-cluster-discovery=false` leaves the discovery service registry out of the configuration.

### Several control plane nodes

Every instance holds its own state, so a node registered only with one instance is invisible to nodes that talk to another.
There are two ways to make all nodes see the same members: one leader instance that the others follow, or every node registering with every instance.
We chose the second.

A leader needs an election, and the only consensus store on the control plane is etcd.
Discovery, however, is what lets nodes build KubeSpan, and KubeSpan may be the only path between control plane nodes before etcd forms, so an election that depends on etcd can wait forever for itself.
A leader also needs a replication or proxy protocol between instances, and every failover loses the records that the old leader held until the nodes send them again.
Registering with every instance needs neither: the nodes already send their record every 15 minutes and after every reconnect, and the discovery controller of Talos 1.14 already runs one client per configured endpoint and merges what they return.

A node learns the set of instances in three ways:

1. The configured in-cluster endpoint is the seed. Behind a virtual IP or a load balancer, it reaches one of the instances.
2. Among the affiliates that a node receives, the ones with the control plane machine type name the other instances. The node adds a client for each of them, at the first address of that node on port 3000, named `in-cluster/<node ID>`.
3. Control plane nodes also read the etcd member list once etcd is up, which names every control plane node even when the seed happened to land on the same instance each time.

Every control plane node registers with its own instance, so every instance knows at least its own node, and knowledge spreads along every connection.
The client of a node that leaves the cluster sends `AffiliateDelete` to every instance it knows.
The cost is small: with three control plane nodes, each node keeps three connections and sends its record, under 1 KiB, three times every 15 minutes.

### Failure behaviour

**One control plane node stops.** Its instance disappears, and the clients connected to it retry with backoff. The other instances still hold every record, because every node registered with all of them, so no node disappears from the member list. The record of the stopped node expires after its TTL of 30 minutes unless the node comes back. The seed endpoint keeps working if it is a virtual IP or a load balancer with health checks.

**`discoveryd` restarts.** The instance restores its state from the snapshot. The clients see their watch stream break, reconnect and send their records again, which corrects anything that changed while the service was down. The recipe test on Talos showed the same recovery for a restarted static pod.

**All control plane nodes are unreachable.** The clients keep the last list of affiliates they received and keep retrying. KubeSpan peers that are already configured stay up, because WireGuard does not talk to the discovery service. New nodes cannot join until a control plane node is back, which is also true of Kubernetes itself.

**Network partition.** Each side sees the nodes that registered with the instances on its side. When the partition heals, the clients reconnect, send their records and receive full snapshots, so both sides converge within one reconnect.

**A control plane node is added.** It registers with the seed and with its own instance. Other nodes see a new affiliate with the control plane machine type and connect to its instance.

**The certificate expires** because the node clock was wrong. The controller issues a new certificate when the time status changes, and the clients reconnect when the server presents it.

### KubeSpan

The in-cluster service runs on nodes that are KubeSpan peers, which the hosted service never was.
The recipe test on Talos found the consequence.
With the default `forceRouting`, KubeSpan sends traffic to a peer through WireGuard as soon as it knows the peer, before the tunnel is up.
When a new node registered, the control plane node holding the service learned its key and started to send the replies of the discovery service to it through the tunnel.
The new node had not received the keys of the control plane yet, so the replies never arrived, the node never received the keys, and it stayed outside the mesh.
Setting `allowDownPeerBypass: true` in `KubeSpanConfig`, which sends traffic directly until the tunnel is up, fixed it.

The same test found a second problem with a virtual IP as the endpoint.
KubeSpan accepts packets from a peer only from the addresses that the peer published, and the node holding the virtual IP publishes it as one of its addresses.
After the virtual IP moved to another control plane node, the answers of the new holder came through the tunnel from an address that the other nodes still assigned to the old holder, and WireGuard dropped them.
The recipe for Talos therefore lists the node address of every control plane node as a separate endpoint.

HeimdallOS keeps the stricter default for other traffic and exempts only the discovery traffic: machined adds an nftables rule, before the KubeSpan marking rules, that leaves TCP traffic to and from port 3000 outside KubeSpan.
The rule fixes both problems, because neither the first answers to a new node nor the answers from a virtual IP go through a tunnel.
Clients also connect to every instance at its node address, as the section on several control plane nodes describes, so a node depends on the virtual IP only until it knows the instances.
The records in this traffic are encrypted end to end and the connection is protected by TLS, so it does not need the tunnel.

### Bootstrap

During bootstrap the first control plane node runs `discoveryd` as soon as its network is up, before etcd and Kubernetes.
Nodes that join later reach it through the cluster endpoint.
Discovery works for clusters whose control plane nodes reach each other directly or through the cluster endpoint.
A cluster whose control plane nodes can reach each other only through KubeSpan cannot use the in-cluster service to bootstrap, because KubeSpan needs discovery to form; such a cluster keeps an external discovery service.

## Compatibility

Configurations that set an endpoint, including `https://discovery.talos.dev/`, keep that endpoint, and no `discoveryd` runs.
An upgrade does not change the configuration of an existing cluster; an operator moves it to in-cluster discovery by changing the endpoint with `talosctl patch`.
The resource type `DiscoveryServiceCertificates.secrets.talos.dev` is new; no existing resource changes.
`talosctl` gains the `--in-cluster-discovery` flag of `gen config`; no flag changes meaning.
A cluster that runs the static pod from the recipe and moves to HeimdallOS removes the static pod first, because `discoveryd` uses the same port.

## Security

The discovery protocol does not authenticate clients, so anyone who reaches port 3000 can read the encrypted records of the cluster and register records of their own under its cluster ID.
This is the same exposure as with the hosted service, limited to the networks that reach the control plane.
The records stay encrypted end to end with the key derived from the cluster secret, which the service never has.
Accepting only its own cluster ID keeps the service from storing data for anyone else, and the limits of discovery-service (record size, nodes per cluster, watch streams) bound what a client can make it hold.
When the ingress firewall of HeimdallOS is enabled, `gen config` adds a rule that opens port 3000 to the cluster subnets.

## Testing

- Unit tests: the certificate controller (names, CA, removal when a node stops being a control plane node), the trust pool of the discovery client, and the endpoint written by `gen config` for IP, DNS and IPv6 cluster endpoints and for both version contracts.
- Integration tests in discovery-service: the real `discovery-client` library against the server, including restart from a snapshot and the cluster ID restriction.
- End-to-end test in QEMU: three control plane nodes and one worker with KubeSpan and the default `forceRouting`, and with no route to `discovery.talos.dev`. The test checks that `talosctl get members` lists all four nodes and that all KubeSpan peers are up, stops one control plane node and checks that the member list stays complete, then restarts `discoveryd` and checks that it recovers.

## Plan

1. Done in the first pull request: this design, the certificate controller and resource, trust of the machine CA in the discovery client, and `gen config --in-cluster-discovery`.
2. Done in HeimdallOS/heimdall#25: the server package and the cluster ID restriction in discovery-service (HeimdallOS/discovery-service#4); the `discoveryd` service, its certificate files and its data directory `/var/lib/discoveryd`; one client per control plane instance; the KubeSpan exemption for discovery traffic; the QEMU end-to-end test `hack/test/e2e-discovery.sh`; the switch of the `gen config` default.

## Prior art

`docs/talos-in-cluster.md` in HeimdallOS/discovery-service runs the same server as a static pod on the control plane of a plain Talos cluster, with a CA of its own and the endpoint on the cluster virtual IP. The test run recorded there, on Talos v1.14.8 in QEMU, is the reference behaviour for this design.
