// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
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

	// captureSlots limits the number of concurrent packet captures (buffered channel used as semaphore).
	captureSlots chan struct{}

	// kubeClient returns a client of the cluster API; tests replace it.
	kubeClient func(context.Context) (kubernetes.Interface, error)
}

// NewServer creates the server for the node machine runs on.
func NewServer(machine Machine, logger *zap.Logger) *Server {
	s := &Server{
		local:        &local{machine: machine, logger: logger},
		creds:        &credentials{st: machine.Resources()},
		logger:       logger,
		captureSlots: make(chan struct{}, maxConcurrentCaptures),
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
	// proxyPath is what follows the subresource proxy, such as the name of a network check.
	proxyPath string
}

// path returns the path of the request on the node it is about.
func (r *request) path() string {
	path := resourcePath(r.kind.Plural, r.name, r.subresource)

	if r.proxyPath != "" {
		path += "/" + r.proxyPath
	}

	return path
}

// ServeHTTP implements http.Handler: it authenticates the caller, answers discovery, and passes
// resource requests to the handler of their verb after an authorization check.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	c, err := s.authenticate(ctx, r)
	if err != nil {
		s.writeError(w, err)

		return
	}

	path := strings.TrimSuffix(r.URL.Path, "/")

	if s.serveDiscovery(w, r, path) {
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

	if err = s.authorize(ctx, c, req); err != nil {
		s.writeError(w, err)

		return
	}

	if c.Aggregated && req.kind.DirectOnly {
		s.writeError(w, errDirectOnly(req.kind))

		return
	}

	s.dispatch(w, r, c, req)
}

// dispatch passes an authorized request to the handler of its verb, logging every action.
func (s *Server) dispatch(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	if req.verb == verbCreate {
		s.logger.Info("action requested",
			zap.String("resource", req.kind.Plural),
			zap.String("user", callerName(c.User, c.Roles)),
			zap.String("forwarded_by", r.Header.Get(headerForwardedFor)),
		)
	}

	switch {
	case req.subresource != "":
		s.serveSubresource(w, r, c, req)
	case req.verb == verbList:
		s.serveList(w, r, c, req)
	case req.verb == verbGet:
		s.serveGet(w, r, c, req)
	case req.verb == verbCreate:
		s.serveCreate(w, r, c, req)
	}
}

// serveSubresource passes an authorized request for a subresource to its handler.
func (s *Server) serveSubresource(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	switch req.kind.Plural + "/" + req.subresource {
	case resourceDiagnostics + "/" + subresourceProxy:
		s.serveDiagnostics(w, r, c, req)
	case resourceEtcdRecoveries + "/" + subresourceSnapshot:
		s.serveSnapshotUpload(w, r, c, req)
	case resourceEtcdSnapshots + "/" + subresourceProxy:
		s.serveEtcdSnapshot(w, r, c, req)
	case resourceKernelLogs + "/" + subresourceLog:
		s.serveKernelLog(w, r, c, req)
	case resourceNodeServices + "/" + subresourceLog:
		s.serveLog(w, r, c, req)
	case resourcePacketCaptures + "/" + subresourceProxy:
		s.servePacketCapture(w, r, c, req)
	case resourceSupportBundles + "/" + subresourceArchive:
		s.serveSupportBundle(w, r, c, req)
	default:
		s.writeError(w, errNotFound(req.kind, req.name+"/"+req.subresource))
	}
}

// authenticate identifies the caller: kube-apiserver or a token holder on the aggregated server
// name, a node API client on any other.
func (s *Server) authenticate(ctx context.Context, r *http.Request) (*caller, error) {
	if r.TLS != nil && r.TLS.ServerName == AggregatedServerName {
		return authenticateAggregated(ctx, r, s.kubeClient)
	}

	return authenticateNode(r)
}

// authorize checks the request with Kubernetes RBAC for an aggregated caller, and with the node
// API roles for a node API client.
func (s *Server) authorize(ctx context.Context, c *caller, req *request) error {
	if !c.Aggregated {
		return authorizeNode(c, req.kind, req.verb, req.subresource)
	}

	client, err := s.kubeClient(ctx)
	if err != nil {
		return err
	}

	// For operator-only subresources, ask SAR for "create" instead of "get".
	// ClusterRoles grant create on these subresources to operators+admins, not readers.
	verbForSAR := req.verb
	if req.subresource != "" && req.kind.subresourceNeedsCreate(req.subresource) {
		verbForSAR = verbCreate
	}

	return authorizeAggregated(ctx, client, c, req.kind, verbForSAR, req.name, req.subresource)
}

// serveDiscovery answers the health and discovery paths, and reports whether path was one of them.
func (s *Server) serveDiscovery(w http.ResponseWriter, r *http.Request, path string) bool {
	switch path {
	case "/healthz", "/livez", "/readyz":
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "ok") //nolint:errcheck
	case "/apis":
		s.writeJSON(w, http.StatusOK, apiGroupList())
	case "/apis/" + Group:
		s.writeJSON(w, http.StatusOK, apiGroup())
	case "/apis/" + GroupVersion:
		all, err := kinds(r.Context(), s.local.machine.Resources())
		if err != nil {
			s.writeError(w, err)

			return true
		}

		s.writeJSON(w, http.StatusOK, apiResourceList(all))
	default:
		return false
	}

	return true
}

// parseRequest finds the kind, the object name, the subresource and the verb of a request to a
// path under the group version.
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
	case 4:
		req.name = parts[1]
		req.subresource = parts[2]
		req.proxyPath = parts[3]
	default:
		return nil, errNotFound(req.kind, rest)
	}

	verb, err := verbOf(req, method, query)
	if err != nil {
		return nil, err
	}

	// the verbs of a kind don't cover its subresources, which verbOf has already checked
	if req.subresource == "" && !req.kind.allows(verb) {
		return nil, errMethodNotSupported(req.kind, verb)
	}

	req.verb = verb

	return req, nil
}

// verbOf maps the HTTP method of a request to the Kubernetes verb, refusing watch, which v1alpha1
// does not serve.
func verbOf(req *request, method string, query map[string][]string) (string, error) {
	if req.subresource != "" {
		return subresourceVerbOf(req, method)
	}

	switch {
	case method == http.MethodGet && req.name == "":
		if isWatch(query) {
			return "", errMethodNotSupported(req.kind, "watch")
		}

		return verbList, nil
	case method == http.MethodGet:
		return verbGet, nil
	case method == http.MethodPost && req.name == "":
		return verbCreate, nil
	default:
		return "", errMethodNotSupported(req.kind, strings.ToLower(method))
	}
}

// subresourceVerbOf maps a request for a subresource of a kind that has it: everything is read with
// GET, except the snapshot for a recovery, which is uploaded with POST.
func subresourceVerbOf(req *request, method string) (string, error) {
	allowed, verb := http.MethodGet, verbGet

	switch {
	case req.kind.TakesSnapshot && req.subresource == subresourceSnapshot && req.proxyPath == "":
		allowed, verb = http.MethodPost, verbCreate
	case !req.kind.allowsSubresource(req.subresource), !req.kind.allowsProxyPath(req.subresource, req.proxyPath):
		return "", errNotFound(req.kind, strings.TrimSuffix(req.name+"/"+req.subresource+"/"+req.proxyPath, "/"))
	}

	if method != allowed {
		return "", errMethodNotSupported(req.kind, strings.ToLower(method))
	}

	return verb, nil
}

// isWatch reports whether a list request asks for a watch.
func isWatch(query map[string][]string) bool {
	w := query["watch"]

	return len(w) > 0 && w[0] != "false" && w[0] != "0"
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
		// the name is only for messages, and a node without one can still answer
		name, _ := s.local.nodeName(ctx) //nolint:errcheck

		return target{Name: name, Local: true}, nil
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
	case resourceImagePulls:
		obj, err = s.local.createImagePull(ctx, req.kind, body, dryRun)
	case resourceWipes:
		obj, err = s.local.createWipe(ctx, req.kind, body, dryRun)
	case resourceUpgrades:
		obj, err = s.local.createUpgrade(ctx, req.kind, body, dryRun)
	case resourceEtcdAlarmDisarms:
		obj, err = s.local.createEtcdAlarmDisarm(ctx, req.kind, body, dryRun)
	case resourceEtcdForfeits:
		obj, err = s.local.createEtcdForfeitLeadership(ctx, req.kind, body, dryRun)
	case resourceEtcdRemovals:
		obj, err = s.local.createEtcdRemoval(ctx, req.kind, body, dryRun)
	case resourceEtcdDefragments:
		obj, err = s.local.createEtcdDefragment(ctx, req.kind, body, dryRun)
	case resourceEtcdDowngrades:
		obj, err = s.local.createEtcdDowngrade(ctx, req.kind, body, dryRun)
	case resourceEtcdRecoveries:
		obj, err = s.local.createEtcdRecovery(ctx, req.kind, body, dryRun)
	default:
		err = errMethodNotSupported(req.kind, verbCreate)
	}

	if err != nil {
		s.logger.Info("action refused", zap.String("resource", req.kind.Plural), zap.String("user", callerName(c.User, c.Roles)), zap.Error(err))
		s.writeError(w, err)

		return
	}

	s.logger.Info("action accepted",
		zap.String("resource", req.kind.Plural),
		zap.String("name", nameOf(obj)),
		zap.String("user", callerName(c.User, c.Roles)),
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

// serveLog streams the log of a service, from this node or forwarded to the node that runs it.
func (s *Server) serveLog(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()

	t, err := s.resolve(ctx, c, req)
	if err != nil {
		s.writeError(w, err)

		return
	}

	if !t.Local {
		s.forwardSubresource(w, r, t, c, req)

		return
	}

	id, err := s.localServiceID(ctx, req)
	if err != nil {
		s.writeError(w, err)

		return
	}

	query := r.URL.Query()

	tailLines, err := parseTailLines(query.Get("tailLines"))
	if err != nil {
		s.writeError(w, err)

		return
	}

	reader, err := s.local.machine.ServiceLog(ctx, id, query.Get("follow") == "true", tailLines)
	if err != nil {
		s.writeError(w, err)

		return
	}

	defer reader.Close() //nolint:errcheck

	streamCopy(w, reader) //nolint:errcheck // a followed log ends when the client leaves
}

// forwardSubresource passes a request for a log or an archive to the node it is about and copies
// the answer.
func (s *Server) forwardSubresource(w http.ResponseWriter, r *http.Request, t target, c *caller, req *request) {
	resp, err := s.forward(r.Context(), t, c, req.kind.nodeRole(verbGet, req.subresource), http.MethodGet, req.path(), r.URL.Query(), nil)
	if err != nil {
		s.writeError(w, err)

		return
	}

	defer resp.Body.Close() //nolint:errcheck

	copyResponse(w, resp)
}

// localServiceID returns the ID of the service on this node that the object name refers to.
func (s *Server) localServiceID(ctx context.Context, req *request) (string, error) {
	node, err := s.local.nodeName(ctx)
	if err != nil {
		return "", err
	}

	id, ok := idOf(node, req.name)
	if !ok {
		return "", errNotFound(req.kind, req.name)
	}

	exists, err := s.local.serviceExists(ctx, id)
	if err != nil {
		return "", err
	}

	if !exists {
		return "", errNotFound(req.kind, req.name)
	}

	return id, nil
}

// parseTailLines reads the tailLines parameter; an empty value means the whole log, -1.
func parseTailLines(value string) (int, error) {
	if value == "" {
		return -1, nil
	}

	tailLines, err := strconv.Atoi(value)
	if err != nil || tailLines < 0 {
		return 0, badRequest("tailLines must be a number of lines, not %q", value)
	}

	return tailLines, nil
}

// streamCopy copies a log to the client as plain text, flushing after every read so that a
// followed log arrives line by line. A log holds whatever services print, so the browser is told
// not to guess another content type.
//
// It returns an error when r ends early. A client that is gone is not an error.
func streamCopy(w http.ResponseWriter, r io.Reader) error {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher) //nolint:errcheck

	buf := make([]byte, 32*1024)

	for {
		n, err := r.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return nil //nolint:nilerr // the client is gone, nobody is left to tell
			}

			if flusher != nil {
				flusher.Flush()
			}
		}

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("reading the stream: %w", err)
		}
	}
}

// copyResponse passes the answer of another node on. When that node breaks off, the connection to the
// client is cut as well, because the client would take the part it has for the whole answer.
func copyResponse(w http.ResponseWriter, resp *http.Response) {
	for _, h := range []string{"Content-Type", "Content-Disposition", "Warning", "X-Content-Type-Options"} {
		for _, v := range resp.Header.Values(h) {
			w.Header().Add(h, v)
		}
	}

	w.WriteHeader(resp.StatusCode)

	if err := streamCopy(w, resp.Body); err != nil {
		abortResponse()
	}
}

// abortResponse cuts the connection to the client. After the headers are sent this is the only way
// to show that the body is incomplete: if the handler returned, the client would take the part it
// has for the whole file.
func abortResponse() {
	panic(http.ErrAbortHandler) //nolint:forbidigo // net/http recovers this value and only closes the connection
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
