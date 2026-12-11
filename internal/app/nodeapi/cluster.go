// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/siderolabs/talos/pkg/machinery/role"
)

// forwardTimeout bounds a request a control plane sends to another node, except log streams.
const forwardTimeout = 20 * time.Second

// target is a node a request goes to.
type target struct {
	Name    string
	Address string
	Local   bool
}

// clusterNodes lists the nodes of the cluster from the Kubernetes API, with the address
// nodeapi of each node is reached on.
func (s *Server) clusterNodes(ctx context.Context) ([]target, error) {
	client, err := s.kubeClient(ctx)
	if err != nil {
		return nil, err
	}

	nodes, err := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, errUnavailable("failed to list the nodes of the cluster: %s", err)
	}

	local, err := s.local.nodeName(ctx)
	if err != nil {
		return nil, err
	}

	targets := make([]target, 0, len(nodes.Items))

	for _, node := range nodes.Items {
		t := target{Name: node.Name, Local: node.Name == local}

		for _, addr := range node.Status.Addresses {
			if addr.Type == corev1.NodeInternalIP {
				t.Address = addr.Address

				break
			}
		}

		targets = append(targets, t)
	}

	sort.Slice(targets, func(i, j int) bool { return targets[i].Name < targets[j].Name })

	return targets, nil
}

// namesNodes reports whether a label selector names nodes with node.heimdallos.dev/name.
func namesNodes(selector labels.Selector) bool {
	requirements, _ := selector.Requirements()

	for _, req := range requirements {
		if req.Key() == NodeLabel {
			return true
		}
	}

	return false
}

// selectTargets narrows the nodes to the ones a label selector names with node.heimdallos.dev/name.
func selectTargets(all []target, selector labels.Selector) []target {
	requirements, _ := selector.Requirements()

	var names []string

	restricted := false

	for _, req := range requirements {
		if req.Key() != NodeLabel {
			continue
		}

		switch req.Operator() { //nolint:exhaustive
		case "=", "==", "in":
			restricted = true

			names = append(names, req.Values().List()...)
		}
	}

	if !restricted {
		return all
	}

	var selected []target

	for _, t := range all {
		for _, name := range names {
			if t.Name == name {
				selected = append(selected, t)
			}
		}
	}

	return selected
}

// targetOfName finds the node an object belongs to from its name, "<node>.<id>" or "<node>".
// Node names may contain dots, so the longest node name which matches wins.
func targetOfName(all []target, name string) (target, bool) {
	var (
		best  target
		found bool
	)

	for _, t := range all {
		if name == t.Name || strings.HasPrefix(name, t.Name+".") {
			if !found || len(t.Name) > len(best.Name) {
				best, found = t, true
			}
		}
	}

	return best, found
}

func targetByName(all []target, name string) (target, bool) {
	for _, t := range all {
		if t.Name == name {
			return t, true
		}
	}

	return target{}, false
}

// forward sends a request to nodeapi on another node, with the impersonator certificate of this
// control plane and the node API role the request needs.
func (s *Server) forward(ctx context.Context, t target, c *caller, nodeRole role.Role, method, path string, query url.Values, body []byte) (*http.Response, error) {
	if t.Address == "" {
		return nil, errUnavailable("node %s has no internal IP address in the cluster API, so it cannot be reached", t.Name)
	}

	tlsConfig, err := s.creds.forwardTLS(ctx)
	if err != nil {
		return nil, errUnavailable("%s", err)
	}

	u := url.URL{
		Scheme:   "https",
		Host:     net.JoinHostPort(t.Address, strconv.Itoa(Port)),
		Path:     path,
		RawQuery: query.Encode(),
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("building the request to node %s: %w", t.Name, err)
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerForwardRole, string(nodeRole))
	req.Header.Set(headerRemoteUser, c.User)

	if local, err := s.local.nodeName(ctx); err == nil {
		req.Header.Set(headerForwardedFor, local)
	}

	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:     tlsConfig,
			TLSHandshakeTimeout: 10 * time.Second,
			DisableKeepAlives:   true,
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, errUnavailable("node %s (%s) did not answer: %s", t.Name, t.Address, err)
	}

	return resp, nil
}

// remoteList fetches the objects of kind k from another node.
func (s *Server) remoteList(ctx context.Context, t target, c *caller, k *kind) ([]object, error) {
	ctx, cancel := context.WithTimeout(ctx, forwardTimeout)
	defer cancel()

	resp, err := s.forward(ctx, t, c, k.nodeRole(verbList), http.MethodGet, resourcePath(k.Plural, "", ""), nil, nil)
	if err != nil {
		return nil, err
	}

	defer resp.Body.Close() //nolint:errcheck

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, errUnavailable("node %s: %s", t.Name, err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, remoteError(t, resp.StatusCode, raw)
	}

	var list struct {
		Items []object `json:"items"`
	}

	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, errUnavailable("node %s returned a list which cannot be decoded: %s", t.Name, err)
	}

	return list.Items, nil
}

// remoteError turns the Status another node returned into an error for the client.
func remoteError(t target, code int, raw []byte) error {
	var status metav1.Status

	if err := json.Unmarshal(raw, &status); err == nil && status.Kind == "Status" {
		status.Message = fmt.Sprintf("node %s: %s", t.Name, status.Message)

		return &apierrors.StatusError{ErrStatus: status}
	}

	return apierrors.NewGenericServerResponse(code, "", groupResource(&kind{}), "", fmt.Sprintf("node %s: %s", t.Name, strings.TrimSpace(string(raw))), 0, false)
}

// fanOut lists kind k on every target in parallel. A node which does not answer is reported in
// the warnings and left out, as a list from talosctl with several nodes reports each failed node.
func (s *Server) fanOut(ctx context.Context, targets []target, c *caller, k *kind) ([]object, []string) {
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		items    []object
		warnings []string
	)

	for _, t := range targets {
		wg.Go(func() {
			var (
				got []object
				err error
			)

			if t.Local {
				got, err = s.local.list(ctx, k)
			} else {
				got, err = s.remoteList(ctx, t, c, k)
			}

			mu.Lock()
			defer mu.Unlock()

			if err != nil {
				warnings = append(warnings, fmt.Sprintf("node %s left out: %s", t.Name, err))

				return
			}

			items = append(items, got...)
		})
	}

	wg.Wait()

	sort.Slice(items, func(i, j int) bool { return nameOf(items[i]) < nameOf(items[j]) })
	sort.Strings(warnings)

	return items, warnings
}

func resourcePath(plural, name, subresource string) string {
	path := "/apis/" + GroupVersion + "/" + plural

	if name != "" {
		path += "/" + url.PathEscape(name)
	}

	if subresource != "" {
		path += "/" + subresource
	}

	return path
}
