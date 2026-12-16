// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

var diagHTTPFlags struct {
	diagFamilyFlags

	insecure   bool
	serverName string
	source     string
	timeout    time.Duration
}

var diagHTTPCmd = &cobra.Command{
	Use:   "http <url>",
	Short: "Check an HTTP, TLS or TCP endpoint from the node",
	Long: `Connect from the node to an endpoint and print how long every step took: the name lookup,
the TCP connect, the TLS handshake with the certificates the server sent, the time to the
first byte of the response and the reading of the body.

The URL is http:// or https:// for a GET request, tls://host:port for the TCP connect and the
TLS handshake only, or tcp://host:port for the TCP connect only. The check speaks HTTP/1.1,
does not follow redirects, and discards the body after 1 MiB. Certificates are verified
against the root certificates of the node; --insecure completes the handshake with a
certificate that does not verify, and still prints why it does not.

The command fails when a step fails. An HTTP error status, such as 503, is not a failure,
because the server answered.`,
	Example: `  talosctl -n 172.20.0.2 diag http https://registry.k8s.io/v2/
  talosctl -n 172.20.0.2 diag http tls://172.20.0.1:6443 --server-name kubernetes
  talosctl -n 172.20.0.2 diag http tcp://172.20.0.3:2379`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runDiag(cmd.Context(), &diagHTTPFlags, "diag http", func(ctx context.Context, c diagnostics.DiagnosticsClient) error {
			stream, err := c.HTTPCheck(ctx, &diagnostics.HTTPCheckRequest{
				Url:                args[0],
				Timeout:            optionalDuration(diagHTTPFlags.timeout),
				InsecureSkipVerify: diagHTTPFlags.insecure,
				ServerName:         diagHTTPFlags.serverName,
				Source:             diagHTTPFlags.source,
				Family:             diagHTTPFlags.family(),
			})
			if err != nil {
				return explainDiagError(err)
			}

			return printHTTPCheck(safeout.Stdout(), stream)
		})
	},
}

var httpPhaseNames = map[diagnostics.HTTPCheckPhase]string{
	diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_DNS:        "name lookup",
	diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_CONNECT:    "TCP connect",
	diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_TLS:        "TLS handshake",
	diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_FIRST_BYTE: "first byte",
	diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_BODY:       "body",
}

func printHTTPCheck(w io.Writer, stream diagStream[diagnostics.HTTPCheckResponse]) error {
	var result *diagnostics.HTTPCheckResult

	err := receiveAll(stream, func(resp *diagnostics.HTTPCheckResponse) error {
		switch ev := resp.GetEvent().(type) {
		case *diagnostics.HTTPCheckResponse_Step:
			printHTTPStep(w, ev.Step)
		case *diagnostics.HTTPCheckResponse_Result:
			result = ev.Result
		}

		return nil
	})
	if err != nil {
		return err
	}

	if result == nil {
		return errors.New("the node ended the check without a result")
	}

	summary := result.GetStatus()
	if result.GetProtocol() != "" {
		summary = result.GetProtocol() + " " + summary
	}

	if result.GetLocation() != "" {
		summary += ", redirects to " + result.GetLocation()
	}

	fmt.Fprintf(w, "%-14s %12s  %s\n", "total", formatRTT(result.GetTotal()), summary)

	if !result.GetSuccess() {
		return fmt.Errorf("the check failed at the %s", result.GetError())
	}

	return nil
}

func printHTTPStep(w io.Writer, step *diagnostics.HTTPCheckStep) {
	detail := step.GetDetail()

	if tls := step.GetTls(); tls != nil && step.GetError() == "" {
		parts := []string{tls.GetVersion(), tls.GetCipherSuite()}

		if tls.GetAlpn() != "" {
			parts = append(parts, "ALPN "+tls.GetAlpn())
		}

		if tls.GetVerified() {
			parts = append(parts, "certificate verified")
		} else {
			parts = append(parts, "certificate NOT verified: "+tls.GetVerifyError())
		}

		detail = strings.Join(parts, ", ")
	}

	if step.GetError() != "" {
		detail = "FAILED: " + step.GetError()
	}

	fmt.Fprintf(w, "%-14s %12s  %s\n", httpPhaseNames[step.GetPhase()], formatRTT(step.GetDuration()), detail)

	for i, cert := range step.GetTls().GetCertificates() {
		role := "certificate"
		if i > 0 {
			role = "chain"
		}

		names := append(append([]string{}, cert.GetDnsNames()...), cert.GetIpAddresses()...)

		fmt.Fprintf(w, "  %-12s %s, valid until %s", role, cert.GetSubject(), cert.GetNotAfter().AsTime().Format(time.DateOnly))

		if len(names) > 0 {
			fmt.Fprintf(w, ", names %s", strings.Join(names, " "))
		}

		fmt.Fprintln(w)
	}
}

func init() {
	diagHTTPCmd.Flags().BoolVarP(&diagHTTPFlags.insecure, "insecure", "k", false, "complete the TLS handshake even if the certificate does not verify")
	diagHTTPCmd.Flags().StringVar(&diagHTTPFlags.serverName, "server-name", "", "server name for TLS (SNI) and certificate verification")
	diagHTTPCmd.Flags().StringVar(&diagHTTPFlags.source, "source", "", "connect from this address of the node")
	diagHTTPCmd.Flags().DurationVar(&diagHTTPFlags.timeout, "timeout", 10*time.Second, "time for the whole check (at most 1m)")
	diagHTTPFlags.register(diagHTTPCmd)

	diagCmd.AddCommand(diagHTTPCmd)
}
