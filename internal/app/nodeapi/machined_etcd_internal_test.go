// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"crypto/tls"
	stdx509 "crypto/x509"
	"net"
	"testing"
	"time"

	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"google.golang.org/grpc"
	grpccreds "google.golang.org/grpc/credentials"

	etcdres "github.com/siderolabs/talos/pkg/machinery/resources/etcd"
)

// fakeEtcdMember answers status requests with the errors the member reports.
type fakeEtcdMember struct {
	etcdserverpb.UnimplementedMaintenanceServer

	errors []string
}

func (f *fakeEtcdMember) Status(context.Context, *etcdserverpb.StatusRequest) (*etcdserverpb.StatusResponse, error) {
	return &etcdserverpb.StatusResponse{Header: &etcdserverpb.ResponseHeader{}, Errors: f.errors}, nil
}

// issue returns a certificate of the CA for 127.0.0.1 with the given usage.
func issue(t *testing.T, ca *x509.CertificateAuthority, usage stdx509.ExtKeyUsage) *x509.PEMEncodedCertificateAndKey {
	t.Helper()

	keyPair, err := x509.NewKeyPair(ca,
		x509.IPAddresses([]net.IP{net.IPv4(127, 0, 0, 1)}),
		x509.NotAfter(time.Now().Add(time.Hour)),
		x509.ExtKeyUsage([]stdx509.ExtKeyUsage{usage}),
	)
	require.NoError(t, err)

	return x509.NewCertificateAndKeyFromKeyPair(keyPair)
}

// serveEtcdMember serves the member, which like etcd accepts only client certificates of the CA,
// and returns its client URL.
func serveEtcdMember(t *testing.T, ca *x509.CertificateAuthority, member *fakeEtcdMember) string {
	t.Helper()

	serving := issue(t, ca, stdx509.ExtKeyUsageServerAuth)

	cert, err := tls.X509KeyPair(serving.Crt, serving.Key)
	require.NoError(t, err)

	server := grpc.NewServer(grpc.Creds(grpccreds.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    poolOf([]*x509.PEMEncodedCertificate{{Crt: ca.CrtPEM}}),
	})))
	etcdserverpb.RegisterMaintenanceServer(server, member)

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	go server.Serve(listener) //nolint:errcheck

	t.Cleanup(server.Stop)

	return "https://" + listener.Addr().String()
}

func TestMachinedSocketEtcdMemberStatusUsesTheCredentialsInTheState(t *testing.T) {
	t.Parallel()

	ca, err := x509.NewSelfSignedCertificateAuthority()
	require.NoError(t, err)

	st := state.WrapCore(inmem.NewState())
	m := &machinedSocket{ctx: t.Context(), state: st}

	healthy := serveEtcdMember(t, ca, &fakeEtcdMember{})
	corrupt := serveEtcdMember(t, ca, &fakeEtcdMember{errors: []string{"CORRUPT", "NOSPACE"}})

	require.ErrorContains(t, m.EtcdMemberStatus(t.Context(), healthy), "reading the etcd client credentials",
		"a node without etcd credentials cannot tell whether a member answers")

	spec := etcdres.NewClientSpec()
	spec.TypedSpec().AcceptedCAs = []*x509.PEMEncodedCertificate{{Crt: ca.CrtPEM}}
	spec.TypedSpec().Certificate = issue(t, ca, stdx509.ExtKeyUsageClientAuth)
	require.NoError(t, st.Create(t.Context(), spec))

	require.NoError(t, m.EtcdMemberStatus(t.Context(), healthy))
	assert.EqualError(t, m.EtcdMemberStatus(t.Context(), corrupt), "CORRUPT; NOSPACE")
}
