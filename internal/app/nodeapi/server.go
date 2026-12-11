// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/client-go/kubernetes"
)

// maxBodySize bounds the body of a create request.
const maxBodySize = 1 << 20

// Server is nodeapi on one node.
type Server struct {
	local  *local
	creds  *credentials
	logger *zap.Logger

	// kubeClient returns a client of the cluster API; tests replace it.
	kubeClient func(context.Context) (kubernetes.Interface, error)
}

// NewServer creates the server for the node machine runs on.
func NewServer(machine Machine, logger *zap.Logger) *Server {
	s := &Server{
		local:  &local{machine: machine},
		creds:  &credentials{st: machine.Resources()},
		logger: logger,
	}

	s.kubeClient = s.creds.kube

	return s
}

// TLSConfig returns the TLS configuration of the listener: the aggregated server name gets the
// cluster CA certificate, every other connection the node API certificate.
func (s *Server) TLSConfig(ctx context.Context) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if hello.ServerName == AggregatedServerName {
				return s.creds.aggregatedTLS(ctx)
			}

			return s.creds.nodeTLS(ctx)
		},
	}
}

// Run serves the API on Port until ctx is canceled. On control plane nodes it also keeps the
// APIService and its RBAC roles registered in the cluster.
func (s *Server) Run(ctx context.Context) error {
	var lc net.ListenConfig

	listener, err := lc.Listen(ctx, "tcp", net.JoinHostPort("", strconv.Itoa(Port)))
	if err != nil {
		return fmt.Errorf("failed to listen on port %d: %w", Port, err)
	}

	server := &http.Server{
		Handler:           s,
		TLSConfig:         s.TLSConfig(ctx),
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          zap.NewStdLog(s.logger),
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	go s.registerLoop(ctx)

	errCh := make(chan error, 1)

	go func() {
		errCh <- server.ServeTLS(listener, "", "")
	}()

	s.logger.Info("serving the node API group", zap.String("group", GroupVersion), zap.Int("port", Port))

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	server.Shutdown(shutdownCtx) //nolint:errcheck,contextcheck

	return nil
}

// request is a parsed request for a resource.
type request struct {
	kind        *kind
	verb        string
	name        string
	subresource string
}

// ServeHTTP implements http.Handler.
//
//nolint:gocyclo,cyclop
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var (
		c   *caller
		err error
	)

	if r.TLS != nil && r.TLS.ServerName == AggregatedServerName {
		c, err = authenticateAggregated(ctx, r, s.kubeClient)
	} else {
		c, err = authenticateNode(r)
	}

	if err != nil {
		s.writeError(w, err)

		return
	}

	path := strings.TrimSuffix(r.URL.Path, "/")

	switch path {
	case "/healthz", "/livez", "/readyz":
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "ok") //nolint:errcheck

		return
	case "/apis":
		s.writeJSON(w, http.StatusOK, apiGroupList())

		return
	case "/apis/" + Group:
		s.writeJSON(w, http.StatusOK, apiGroup())

		return
	case "/apis/" + GroupVersion:
		all, err := kinds(ctx, s.local.machine.Resources())
		if err != nil {
			s.writeError(w, err)

			return
		}

		s.writeJSON(w, http.StatusOK, apiResourceList(all))

		return
	}

	rest, ok := strings.CutPrefix(path, "/apis/"+GroupVersion+"/")
	if !ok {
		http.NotFound(w, r)

		return
	}

	all, err := kinds(ctx, s.local.machine.Resources())
	if err != nil {
		s.writeError(w, err)

		return
	}

	req, err := parseRequest(all, r.Method, rest, r.URL.Query())
	if err != nil {
		s.writeError(w, err)

		return
	}

	if c.Aggregated {
		var client kubernetes.Interface

		client, err = s.kubeClient(ctx)
		if err == nil {
			err = authorizeAggregated(ctx, client, c, req.kind, req.verb, req.name, req.subresource)
		}
	} else {
		err = authorizeNode(c, req.kind, req.verb)
	}

	if err != nil {
		s.writeError(w, err)

		return
	}

	if req.verb == verbCreate {
		s.logger.Info("action requested",
			zap.String("resource", req.kind.Plural),
			zap.String("user", c.String()),
			zap.String("forwarded_by", r.Header.Get(headerForwardedFor)),
		)
	}

	switch {
	case req.subresource == subresourceLog:
		s.serveLog(w, r, c, req)
	case req.verb == verbList:
		s.serveList(w, r, c, req)
	case req.verb == verbGet:
		s.serveGet(w, r, c, req)
	case req.verb == verbCreate:
		s.serveCreate(w, r, c, req)
	}
}

//nolint:gocyclo,cyclop
func parseRequest(all []*kind, method, rest string, query map[string][]string) (*request, error) {
	parts := strings.Split(rest, "/")

	req := &request{kind: findKind(all, parts[0])}
	if req.kind == nil {
		return nil, errNotFound(&kind{Plural: parts[0]}, "")
	}

	switch len(parts) {
	case 1:
	case 2:
		req.name = parts[1]
	case 3:
		req.name = parts[1]
		req.subresource = parts[2]
	default:
		return nil, errNotFound(req.kind, rest)
	}

	switch {
	case method == http.MethodGet && req.subresource == subresourceLog && req.kind.HasLog:
		req.verb = verbGet
	case req.subresource != "":
		return nil, errNotFound(req.kind, req.name+"/"+req.subresource)
	case method == http.MethodGet && req.name == "":
		req.verb = verbList

		if w := query["watch"]; len(w) > 0 && w[0] != "false" && w[0] != "0" {
			return nil, errMethodNotSupported(req.kind, "watch")
		}
	case method == http.MethodGet:
		req.verb = verbGet
	case method == http.MethodPost && req.name == "":
		req.verb = verbCreate
	default:
		return nil, errMethodNotSupported(req.kind, strings.ToLower(method))
	}

	if !req.kind.allows(req.verb) {
		return nil, errMethodNotSupported(req.kind, req.verb)
	}

	return req, nil
}

func (s *Server) serveList(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()

	selector, err := labels.Parse(r.URL.Query().Get("labelSelector"))
	if err != nil {
		s.writeError(w, badRequest("the label selector is invalid: %s", err))

		return
	}

	var (
		items    []object
		warnings []string
	)

	if !c.Aggregated {
		items, err = s.local.list(ctx, req.kind)
	} else {
		var targets []target

		targets, err = s.clusterNodes(ctx)
		if err == nil {
			targets = selectTargets(targets, selector)

			// cluster-wide state is answered by this control plane, unless the request names nodes
			if req.kind.ClusterWide && !namesNodes(selector) {
				targets = localOnly(targets)
			}

			items, warnings = s.fanOut(ctx, targets, c, req.kind)
		}
	}

	if err != nil {
		s.writeError(w, err)

		return
	}

	filtered := make([]object, 0, len(items))

	for _, item := range items {
		if selector.Matches(labels.Set(labelsOf(item))) {
			filtered = append(filtered, item)
		}
	}

	for _, warning := range warnings {
		w.Header().Add("Warning", fmt.Sprintf("299 - %q", warning))
	}

	s.writeObjects(w, r, req.kind, filtered, true)
}

func localOnly(targets []target) []target {
	for _, t := range targets {
		if t.Local {
			return []target{t}
		}
	}

	return targets
}

func labelsOf(obj object) map[string]string {
	metadata, _ := obj[fieldMetadata].(map[string]any) //nolint:errcheck
	raw, _ := metadata["labels"].(map[string]any)      //nolint:errcheck

	result := make(map[string]string, len(raw))

	for k, v := range raw {
		if s, ok := v.(string); ok {
			result[k] = s
		}
	}

	return result
}

// resolve finds the node a request for an existing object goes to.
func (s *Server) resolve(ctx context.Context, c *caller, req *request) (target, error) {
	if !c.Aggregated {
		return target{Local: true}, nil
	}

	targets, err := s.clusterNodes(ctx)
	if err != nil {
		return target{}, err
	}

	if req.kind.ClusterWide {
		return localOnly(targets)[0], nil
	}

	t, ok := targetOfName(targets, req.name)
	if !ok {
		return target{}, errNotFound(req.kind, req.name)
	}

	return t, nil
}

func (s *Server) serveGet(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()

	t, err := s.resolve(ctx, c, req)
	if err != nil {
		s.writeError(w, err)

		return
	}

	var obj object

	if t.Local {
		obj, err = s.local.get(ctx, req.kind, req.name)
	} else {
		obj, err = s.remoteGet(ctx, t, c, req)
	}

	if err != nil {
		s.writeError(w, err)

		return
	}

	s.writeObjects(w, r, req.kind, []object{obj}, false)
}

func (s *Server) remoteGet(ctx context.Context, t target, c *caller, req *request) (object, error) {
	ctx, cancel := context.WithTimeout(ctx, forwardTimeout)
	defer cancel()

	resp, err := s.forward(ctx, t, c, req.kind.nodeRole(verbGet), http.MethodGet, resourcePath(req.kind.Plural, req.name, ""), nil, nil)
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

	var obj object

	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, errUnavailable("node %s returned an object which cannot be decoded: %s", t.Name, err)
	}

	return obj, nil
}

func (s *Server) serveCreate(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodySize))
	if err != nil {
		s.writeError(w, badRequest("failed to read the request: %s", err))

		return
	}

	if c.Aggregated {
		s.forwardCreate(w, r, c, req, body)

		return
	}

	s.createLocal(w, r, c, req, body)
}

// createLocal performs an action on this node, after checking it.
func (s *Server) createLocal(w http.ResponseWriter, r *http.Request, c *caller, req *request, body []byte) {
	ctx := r.Context()
	dryRun := r.URL.Query().Get("dryRun") == metav1.DryRunAll

	var (
		obj object
		err error
	)

	switch req.kind.Plural {
	case resourceReboots:
		obj, err = s.local.createReboot(ctx, req.kind, body, dryRun)
	case resourceResets:
		obj, err = s.local.createReset(ctx, req.kind, body, dryRun)
	default:
		err = errMethodNotSupported(req.kind, verbCreate)
	}

	if err != nil {
		s.logger.Info("action refused", zap.String("resource", req.kind.Plural), zap.String("user", c.String()), zap.Error(err))
		s.writeError(w, err)

		return
	}

	s.logger.Info("action accepted",
		zap.String("resource", req.kind.Plural),
		zap.String("name", nameOf(obj)),
		zap.String("user", c.String()),
		zap.Bool("dry_run", dryRun),
	)

	s.writeJSON(w, http.StatusCreated, obj)
}

// forwardCreate sends an action to the node its spec.nodeName names, which checks it.
func (s *Server) forwardCreate(w http.ResponseWriter, r *http.Request, c *caller, req *request, body []byte) {
	ctx := r.Context()

	var action struct {
		Spec struct {
			NodeName string `json:"nodeName"`
		} `json:"spec"`
	}

	if err := json.Unmarshal(body, &action); err != nil {
		s.writeError(w, badRequest("the %s object cannot be decoded: %s", req.kind.Kind, err))

		return
	}

	if action.Spec.NodeName == "" {
		s.writeError(w, errInvalid(req.kind, "", field.ErrorList{
			field.Required(field.NewPath("spec", "nodeName"), "name the node, as kubectl get nodes shows it"),
		}))

		return
	}

	targets, err := s.clusterNodes(ctx)
	if err != nil {
		s.writeError(w, err)

		return
	}

	t, ok := targetByName(targets, action.Spec.NodeName)
	if !ok {
		s.writeError(w, errInvalid(req.kind, "", field.ErrorList{
			field.NotFound(field.NewPath("spec", "nodeName"), action.Spec.NodeName),
		}))

		return
	}

	if t.Local {
		s.createLocal(w, r, c, req, body)

		return
	}

	ctx, cancel := context.WithTimeout(ctx, forwardTimeout)
	defer cancel()

	resp, err := s.forward(ctx, t, c, req.kind.nodeRole(verbCreate), http.MethodPost, resourcePath(req.kind.Plural, "", ""), r.URL.Query(), body)
	if err != nil {
		s.writeError(w, err)

		return
	}

	defer resp.Body.Close() //nolint:errcheck

	copyResponse(w, resp)
}

//nolint:gocyclo,cyclop
func (s *Server) serveLog(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()

	t, err := s.resolve(ctx, c, req)
	if err != nil {
		s.writeError(w, err)

		return
	}

	if !t.Local {
		resp, err := s.forward(ctx, t, c, req.kind.nodeRole(verbGet), http.MethodGet, resourcePath(req.kind.Plural, req.name, subresourceLog), r.URL.Query(), nil)
		if err != nil {
			s.writeError(w, err)

			return
		}

		defer resp.Body.Close() //nolint:errcheck

		copyResponse(w, resp)

		return
	}

	node, err := s.local.nodeName(ctx)
	if err != nil {
		s.writeError(w, err)

		return
	}

	id, ok := idOf(node, req.name)
	if !ok {
		s.writeError(w, errNotFound(req.kind, req.name))

		return
	}

	exists, err := s.local.serviceExists(ctx, id)
	if err != nil {
		s.writeError(w, err)

		return
	}

	if !exists {
		s.writeError(w, errNotFound(req.kind, req.name))

		return
	}

	query := r.URL.Query()
	follow := query.Get("follow") == "true"

	tailLines := -1

	if v := query.Get("tailLines"); v != "" {
		tailLines, err = strconv.Atoi(v)
		if err != nil || tailLines < 0 {
			s.writeError(w, badRequest("tailLines must be a number of lines, not %q", v))

			return
		}
	}

	reader, err := s.local.machine.ServiceLog(id, follow, tailLines)
	if err != nil {
		s.writeError(w, err)

		return
	}

	defer reader.Close() //nolint:errcheck

	context.AfterFunc(ctx, func() { reader.Close() }) //nolint:errcheck

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)

	streamCopy(w, reader)
}

// streamCopy copies a stream to the client, flushing after every read so that a followed log
// arrives line by line.
func streamCopy(w http.ResponseWriter, r io.Reader) {
	flusher, _ := w.(http.Flusher) //nolint:errcheck

	buf := make([]byte, 32*1024)

	for {
		n, err := r.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}

			if flusher != nil {
				flusher.Flush()
			}
		}

		if err != nil {
			return
		}
	}
}

func copyResponse(w http.ResponseWriter, resp *http.Response) {
	for _, h := range []string{"Content-Type", "Warning"} {
		for _, v := range resp.Header.Values(h) {
			w.Header().Add(h, v)
		}
	}

	w.WriteHeader(resp.StatusCode)

	streamCopy(w, resp.Body)
}

func (s *Server) writeObjects(w http.ResponseWriter, r *http.Request, k *kind, items []object, isList bool) {
	if wantsTable(r) {
		t, err := table(k, items)
		if err != nil {
			s.writeError(w, err)

			return
		}

		s.writeJSON(w, http.StatusOK, t)

		return
	}

	if !isList {
		s.writeJSON(w, http.StatusOK, items[0])

		return
	}

	s.writeJSON(w, http.StatusOK, object{
		"apiVersion":  GroupVersion,
		"kind":        k.Kind + "List",
		fieldMetadata: map[string]any{"resourceVersion": ""},
		"items":       items,
	})
}

func (s *Server) writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)

	if err := json.NewEncoder(w).Encode(v); err != nil {
		s.logger.Debug("failed to write a response", zap.Error(err))
	}
}

func (s *Server) writeError(w http.ResponseWriter, err error) {
	status := statusOf(err)

	if status.Code == 0 {
		status.Code = http.StatusInternalServerError
	}

	if status.Code >= http.StatusInternalServerError {
		s.logger.Warn("request failed", zap.Error(err))
	}

	status.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}

	s.writeJSON(w, int(status.Code), status)
}

func badRequest(format string, args ...any) error {
	return apierrors.NewBadRequest(fmt.Sprintf(format, args...))
}
