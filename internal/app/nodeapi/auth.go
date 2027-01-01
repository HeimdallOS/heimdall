// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/siderolabs/talos/pkg/machinery/role"
)

// caller is who sent a request.
type caller struct {
	// Aggregated is true for requests which came through kube-apiserver: they are authorized
	// with Kubernetes RBAC and may be forwarded to other nodes.
	Aggregated bool

	User   string
	UID    string
	Groups []string
	Extra  map[string][]string

	// Roles are the node API roles of a caller that connected to the node directly.
	Roles role.Set
}

// callerName names a caller in the log: the Kubernetes user, or the node API roles of a client
// that connected to the node directly. It takes the two fields, not the caller, so that the
// groups and extra attributes read from request headers never reach the log.
func callerName(user string, roles role.Set) string {
	if user == "" {
		return "node API client with roles " + strings.Join(roles.Strings(), ",")
	}

	return user
}

// authenticateNode identifies a client which connected with a certificate of the machine CA.
//
// The roles come from the certificate, as in the node API. A control plane forwarding a request
// holds the impersonator role and names the role it forwards with; it never forwards with more
// than the request needs, because Kubernetes RBAC has already authorized it.
func authenticateNode(r *http.Request) (*caller, error) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		return nil, apierrors.NewUnauthorized("a client certificate of the machine CA is required")
	}

	roles, _ := role.Parse(r.TLS.PeerCertificates[0].Subject.Organization)

	c := &caller{Roles: roles}

	if roles.Includes(role.Impersonator) {
		forwarded, _ := role.Parse([]string{r.Header.Get(headerForwardRole)})
		if forwarded.Empty() {
			return nil, apierrors.NewUnauthorized("a forwarded request must name a known role in " + headerForwardRole)
		}

		c.Roles = forwarded
		c.User = r.Header.Get(headerRemoteUser)
	}

	return c, nil
}

// allowedRoles are the node API roles which may perform a request needing the role required.
func allowedRoles(required role.Role) role.Set {
	switch required { //nolint:exhaustive
	case role.Admin:
		return role.MakeSet(role.Admin)
	case role.Operator:
		return role.MakeSet(role.Admin, role.Operator)
	default:
		return role.MakeSet(role.Admin, role.Operator, role.Reader)
	}
}

func authorizeNode(c *caller, k *kind, verb string, subresource ...string) error {
	required := k.nodeRole(verb, subresource...)

	if !c.Roles.IncludesAny(allowedRoles(required)) {
		return apierrors.NewForbidden(groupResource(k), "", fmt.Errorf("%s of %s needs the node API role %s", verb, k.Plural, required))
	}

	return nil
}

// authenticateAggregated identifies a client which connected to the aggregated server name.
//
// kube-apiserver authenticates the user itself and connects with its front-proxy client
// certificate, passing the user in request headers. Any other client must present a bearer
// token, which kube-apiserver checks with a TokenReview. The request headers are trusted only
// on a connection with the front-proxy certificate.
func authenticateAggregated(ctx context.Context, r *http.Request, kube func(context.Context) (kubernetes.Interface, error)) (*caller, error) {
	if r.TLS != nil && len(r.TLS.VerifiedChains) > 0 && len(r.TLS.PeerCertificates) > 0 {
		return callerFromFrontProxy(r)
	}

	return callerFromToken(ctx, r, kube)
}

// callerFromFrontProxy reads the user that kube-apiserver authenticated from the request headers.
func callerFromFrontProxy(r *http.Request) (*caller, error) {
	if cn := r.TLS.PeerCertificates[0].Subject.CommonName; cn != FrontProxyClientName {
		return nil, apierrors.NewUnauthorized(fmt.Sprintf("client certificate %q is not the front-proxy client of kube-apiserver", cn))
	}

	user := r.Header.Get(headerRemoteUser)
	if user == "" {
		return nil, apierrors.NewUnauthorized("the request names no user in " + headerRemoteUser)
	}

	return &caller{
		Aggregated: true,
		User:       user,
		UID:        r.Header.Get(headerRemoteUID),
		Groups:     r.Header.Values(headerRemoteGroup),
		Extra:      extraFromHeaders(r.Header),
	}, nil
}

// extraFromHeaders collects the extra user attributes from the front-proxy headers. The
// attribute name follows the header prefix, percent-encoded, and is compared in lower case.
func extraFromHeaders(header http.Header) map[string][]string {
	extra := map[string][]string{}

	for name, values := range header {
		suffix, ok := strings.CutPrefix(name, http.CanonicalHeaderKey(headerRemoteExtra))
		if !ok || suffix == "" {
			continue
		}

		key, err := url.PathUnescape(suffix)
		if err != nil {
			// A suffix which is not valid percent-encoding is used as it is, as kube-apiserver does.
			key = suffix
		}

		extra[strings.ToLower(key)] = values
	}

	return extra
}

// callerFromToken checks the bearer token of a client which reached the port directly with a
// TokenReview in kube-apiserver.
func callerFromToken(ctx context.Context, r *http.Request, kube func(context.Context) (kubernetes.Interface, error)) (*caller, error) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		return nil, apierrors.NewUnauthorized("authenticate through kube-apiserver, or send a bearer token")
	}

	client, err := kube(ctx)
	if err != nil {
		return nil, err
	}

	review, err := client.AuthenticationV1().TokenReviews().Create(ctx, &authenticationv1.TokenReview{
		Spec: authenticationv1.TokenReviewSpec{Token: token},
	}, metav1.CreateOptions{})
	if err != nil {
		return nil, errUnavailable("the token could not be checked with kube-apiserver: %s", err)
	}

	if !review.Status.Authenticated {
		return nil, apierrors.NewUnauthorized("kube-apiserver did not accept the token: " + review.Status.Error)
	}

	c := &caller{
		Aggregated: true,
		User:       review.Status.User.Username,
		UID:        review.Status.User.UID,
		Groups:     review.Status.User.Groups,
		Extra:      map[string][]string{},
	}

	for key, values := range review.Status.User.Extra {
		c.Extra[key] = values
	}

	return c, nil
}

// authorizeAggregated asks kube-apiserver whether the caller may perform the request.
//
// kube-apiserver has already authorized a request it proxies; the check is repeated here so
// that a client which reaches the port directly with a token is held to the same RBAC rules.
func authorizeAggregated(ctx context.Context, client kubernetes.Interface, c *caller, k *kind, verb, name, subresource string) error {
	extra := map[string]authorizationv1.ExtraValue{}

	for key, values := range c.Extra {
		extra[key] = values
	}

	review, err := client.AuthorizationV1().SubjectAccessReviews().Create(ctx, &authorizationv1.SubjectAccessReview{
		Spec: authorizationv1.SubjectAccessReviewSpec{
			User:   c.User,
			UID:    c.UID,
			Groups: c.Groups,
			Extra:  extra,
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Verb:        verb,
				Group:       Group,
				Version:     Version,
				Resource:    k.Plural,
				Subresource: subresource,
				Name:        name,
			},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		return errUnavailable("the request could not be authorized with kube-apiserver: %s", err)
	}

	if !review.Status.Allowed {
		reason := review.Status.Reason
		if reason == "" {
			reason = "no RBAC rule allows it"
		}

		resource := k.Plural
		if subresource != "" {
			resource += "/" + subresource
		}

		return apierrors.NewForbidden(groupResource(k), name,
			fmt.Errorf("user %q cannot %s %s in API group %q: %s", c.User, verb, resource, Group, reason))
	}

	return nil
}
