package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/marvell/sprut/internal/credentials"
)

// isSecure reports whether u is HTTPS, or plain HTTP to a loopback address,
// which never crosses the network.
func isSecure(u *url.URL) bool {
	return u.Scheme == "https" || u.Scheme == "http" && isLoopback(u.Hostname())
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// needsLoginError is the error of an OAuth Upstream that has no Credentials
// it can use, with its remedy.
type needsLoginError struct {
	credentials.LoginNeededError
	hint string // the Upstream's Auth.Remedy
}

func (e *needsLoginError) Hint() string { return e.hint }

// Unwrap lets errors.As find the *credentials.LoginNeededError in e.
func (e *needsLoginError) Unwrap() error { return &e.LoginNeededError }

// storedCredentials is the OAuth handler of an HTTP Upstream in serve. It
// sends the stored access token, if there is one, from the first request
// on, renews it when it is about to expire and once when the Upstream
// answers 401, and never starts a Login.
//
// The token goes on each request, and is renewed, in the Upstream's own
// transport (see wrap), not through the SDK's TokenSource and Authorize:
// the SDK gets a token without the request's ctx, so a hung Authorization
// Server would hold the call up past its cancellation, and it ends the
// whole connection when Authorize fails on a cancelled call.
type storedCredentials struct {
	auth     *Auth
	endpoint *url.URL // the Upstream's
	// the client that the Config registers, if any, which the Credentials
	// don't hold
	preregistered *oauthex.ClientCredentials
	source        *credentials.Source // nil when refused
	// refused is why the Upstream can't use OAuth, if it can't: it is not an
	// OAuth Upstream, or there is no Store. It matters only once the server
	// asks for authorization.
	refused error
	oauth   http.RoundTripper // for requests to the Authorization Server and the metadata
	log     *slog.Logger

	mu  sync.Mutex
	err error // the last error a request or Authorize ended with
}

// serving returns the OAuth handler of the HTTP Upstream in serve, which
// carries its requests to the Authorization Server through oauth. An
// Upstream that is not an OAuth Upstream gets one too, which sends no token
// and refuses a 401 with why it is not one.
func (a *Auth) serving(oauth http.RoundTripper, log *slog.Logger) *storedCredentials {
	h := &storedCredentials{
		auth: a, preregistered: preregisteredClient(a.upstream), oauth: oauth, log: log,
	}
	h.endpoint, _ = url.Parse(a.upstream.URL) // parsed already by newHTTPTransport
	store, err := a.store()
	if err != nil {
		h.refused = err
		return h
	}
	h.source = store.Source(a.upstream, h.renewToken, log)
	return h
}

// TokenSource returns nil: wrap's transport sends the token.
func (h *storedCredentials) TokenSource(context.Context) (oauth2.TokenSource, error) {
	return nil, nil
}

// Authorize gets only the 401s that wrap's transport could not renew past,
// and the 403s.
func (h *storedCredentials) Authorize(_ context.Context, _ *http.Request, resp *http.Response) error {
	discard(resp)
	if h.refused != nil {
		if resp.StatusCode == http.StatusUnauthorized {
			return h.fail(h.refused)
		}
		return nil
	}
	if resp.StatusCode == http.StatusForbidden && insufficientScope(resp) {
		return h.fail(&credentials.LoginNeededError{Reason: "the credentials lack a scope that the upstream needs"})
	}
	if resp.StatusCode != http.StatusUnauthorized {
		// Any other 403 is the server's answer to give; the request is
		// retried and fails as it is.
		return nil
	}
	return h.fail(h.source.Unauthorized())
}

// wrap returns the transport of requests to the Upstream, which sends them
// through next with the access token. It renews the token first if it is
// about to expire, and when the Upstream answers 401, then sends the
// request again.
func (h *storedCredentials) wrap(next http.RoundTripper) http.RoundTripper {
	return bearerTransport{h: h, next: next}
}

type bearerTransport struct {
	h    *storedCredentials
	next http.RoundTripper
}

func (t bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	h := t.h
	// Only to the Upstream itself, not wherever it redirects.
	if !sameOrigin(req.URL, h.endpoint) {
		return t.next.RoundTrip(req)
	}
	ctx := req.Context()
	token, err := h.source.Token(ctx)
	if err != nil {
		return nil, h.fail(err)
	}
	resp, err := t.send(req, token)
	canResend := req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
	if err != nil || resp.StatusCode != http.StatusUnauthorized || token == "" || !canResend {
		return resp, err
	}
	metadata := resourceMetadataURL(resp)
	discard(resp)
	if token, err = h.source.Rejected(ctx, token, metadata); err != nil {
		return nil, h.fail(err)
	}
	if req.GetBody != nil {
		req = req.Clone(ctx)
		if req.Body, err = req.GetBody(); err != nil {
			return nil, err
		}
	}
	return t.send(req, token)
}

// send sends req through next with token, if there is one.
func (t bearerTransport) send(req *http.Request, token string) (*http.Response, error) {
	if token != "" {
		// A RoundTripper must not modify the request it is given.
		req = req.Clone(req.Context())
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return t.next.RoundTrip(req)
}

// resourceMetadataURL returns the URL of the Protected Resource Metadata
// that a 401 names, if it names one.
func resourceMetadataURL(resp *http.Response) string {
	return challengeParam(resp, "resource_metadata")
}

// insufficientScope reports whether resp's challenge says that the access
// token lacks a scope (RFC 6750, section 3.1).
func insufficientScope(resp *http.Response) bool {
	return challengeParam(resp, "error") == "insufficient_scope"
}

// challengeParam returns the parameter name of the first challenge of resp
// that has it, or "".
func challengeParam(resp *http.Response, name string) string {
	challenges, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	for _, c := range challenges {
		if v := c.Params[name]; v != "" {
			return v
		}
	}
	return ""
}

// discard closes resp's body, drained, but only so far, so that the
// connection can be reused.
func discard(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
}

// renewToken is the credentials.Refresh of the Upstream. It first checks
// that the Upstream still names the Authorization Server that issued c.
func (h *storedCredentials) renewToken(ctx context.Context, c *credentials.Credentials, metadata string) (*credentials.Credentials, error) {
	issuer, err := h.issuer(ctx, c.Resource, metadata)
	if err != nil {
		return nil, fmt.Errorf("reading the protected resource metadata: %w", err)
	}
	if !sameIssuer(issuer, c.Issuer) {
		// The Credentials are not sent to a server they were not issued by.
		return nil, &credentials.LoginNeededError{Reason: "its authorization server has changed"}
	}

	cfg := &oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: c.TokenURL, AuthStyle: c.AuthStyle}}
	cfg.ClientID, cfg.ClientSecret = h.client(c)
	client := oauthClient(withResource{resource: c.Resource, next: h.oauth})
	tok, err := cfg.TokenSource(context.WithValue(ctx, oauth2.HTTPClient, client), &oauth2.Token{RefreshToken: c.RefreshToken}).Token()
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) && retrieve.ErrorCode == "invalid_grant" {
		return nil, credentials.ErrRefreshRejected
	}
	if err != nil {
		return nil, oauthError(err)
	}

	renewed := *c
	renewed.Token, renewed.Scopes = *tok, grantedScopes(tok, c.Scopes)
	h.log.Debug("credentials renewed", "upstream", h.auth.upstream.Name, "expires", renewed.Expiry)
	return &renewed, nil
}

// client returns the id and secret of the client that renews c: the one
// the Config registers, if any, else the one registered at the Login.
func (h *storedCredentials) client(c *credentials.Credentials) (id, secret string) {
	p := h.preregistered
	if p == nil {
		return c.ClientID, c.ClientSecret
	}
	if p.ClientSecretAuth != nil {
		secret = p.ClientSecretAuth.ClientSecret
	}
	return p.ClientID, secret
}

// issuer returns the issuer of the Authorization Server that the Upstream
// whose canonical URI is resource names in its Protected Resource Metadata,
// looked up where the SDK looks for it at a Login: at metadata, if set, then
// at the well-known URIs (RFC 9728). An Upstream without the metadata is its
// own Authorization Server.
func (h *storedCredentials) issuer(ctx context.Context, resource, metadata string) (string, error) {
	ru, err := url.Parse(resource)
	if err != nil {
		return "", err
	}
	root := (&url.URL{Scheme: ru.Scheme, Host: ru.Host}).String()
	type candidate struct{ link, resource string }
	candidates := []candidate{{wellKnown(ru, ru.Path), resource}, {wellKnown(ru, ""), root}}
	if metadata != "" {
		candidates = append([]candidate{{metadata, resource}}, candidates...)
	}

	client := oauthClient(h.oauth)
	for _, c := range candidates {
		if link, err := url.Parse(c.link); err != nil || !isSecure(link) {
			continue
		}
		meta, err := getResourceMetadata(ctx, client, c.link)
		if err != nil {
			return "", err
		}
		if meta == nil || meta.Resource != c.resource {
			continue
		}
		if len(meta.AuthorizationServers) == 0 {
			return "", errors.New("it names no authorization server")
		}
		return meta.AuthorizationServers[0], nil
	}
	return root, nil
}

// wellKnown returns where the Protected Resource Metadata of a resource
// with path is, on u's origin (RFC 9728, section 3.1).
func wellKnown(u *url.URL, path string) string {
	path = strings.TrimSuffix("/.well-known/oauth-protected-resource/"+strings.TrimLeft(path, "/"), "/")
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: path}).String()
}

// getResourceMetadata returns the Protected Resource Metadata at link, or
// nil if there is none there. A failure to tell, such as a network error or
// a 5xx, is an error.
func getResourceMetadata(ctx context.Context, client *http.Client, link string) (*oauthex.ProtectedResourceMetadata, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, nil
	}
	var meta oauthex.ProtectedResourceMetadata
	if json.NewDecoder(io.LimitReader(resp.Body, maxMetadataBytes)).Decode(&meta) != nil {
		return nil, nil
	}
	return &meta, nil
}

// sameIssuer reports whether a and b name the same issuer, but for a
// trailing slash, which servers are careless about.
func sameIssuer(a, b string) bool {
	return strings.TrimSuffix(a, "/") == strings.TrimSuffix(b, "/")
}

// needsLogin is the error of the Upstream needing a Login, for reason.
func (h *storedCredentials) needsLogin(reason string) error {
	return &needsLoginError{LoginNeededError: credentials.LoginNeededError{Reason: reason}, hint: h.auth.Remedy()}
}

// oauthClient is the HTTP client of requests to an Authorization Server
// and of metadata lookups, through rt. It sets CheckRedirect so that the
// SDK's discovery follows a redirect to a private address, as it would one
// to a public address: an Upstream on a private network has its metadata
// there too.
func oauthClient(rt http.RoundTripper) *http.Client {
	return &http.Client{Transport: errorBodies{next: rt}, Timeout: oauthTimeout, CheckRedirect: oauthRedirects}
}

// oauthRedirects is the CheckRedirect of oauthClient: the SDK's own, less
// its refusal of private addresses.
func oauthRedirects(req *http.Request, via []*http.Request) error {
	if err := tooManyRedirects(via); err != nil {
		return err
	}
	if via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("refused a redirect from HTTPS to %s", req.URL.Scheme)
	}
	return nil
}

// errorBodies reduces the body of every error response it gets from next
// to the OAuth error code in it, if any: the SDK and oauth2 quote the bodies
// of error responses in their errors, and a server may echo a secret there
// or in its error_description.
type errorBodies struct{ next http.RoundTripper }

// maxErrorBytes bounds how much of an error response errorBodies reads.
const maxErrorBytes = 64 << 10

func (t errorBodies) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	if err != nil || resp.StatusCode < 400 {
		return resp, err
	}
	code := oauthErrorCode(resp.Body)
	_ = resp.Body.Close()
	reduced := "{}"
	if code != "" {
		data, _ := json.Marshal(map[string]string{"error": code})
		reduced = string(data)
	}
	resp.Header = resp.Header.Clone()
	resp.Header.Set("Content-Type", "application/json")
	resp.Header.Del("Content-Length")
	resp.Body = io.NopCloser(strings.NewReader(reduced))
	resp.ContentLength = int64(len(reduced))
	return resp, nil
}

// oauthErrorCode returns the OAuth error code in the error response body r,
// or "" if it has none; it reads at most maxErrorBytes.
func oauthErrorCode(r io.Reader) string {
	var body struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(r, maxErrorBytes)).Decode(&body)
	return body.Error
}

// fail records err, if any, as the last error, and returns it, with the
// Upstream's Auth.Remedy if it is a *credentials.LoginNeededError.
func (h *storedCredentials) fail(err error) error {
	var e *credentials.LoginNeededError
	if errors.As(err, &e) {
		err = h.needsLogin(e.Reason)
	}
	if err != nil {
		h.mu.Lock()
		h.err = err
		h.mu.Unlock()
	}
	return err
}

// Err returns the last error that a request or Authorize ended with, which
// the SDK reports only wrapped in its own.
func (h *storedCredentials) Err() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.err
}

// withResource adds the RFC 8707 resource parameter to the token requests
// it sends through next, which oauth2's refresh leaves out.
type withResource struct {
	resource string
	next     http.RoundTripper
}

func (t withResource) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || req.Body == nil {
		return t.next.RoundTrip(req)
	}
	req, err := withForm(req, func(form url.Values) { form.Set("resource", t.resource) })
	if err != nil {
		return nil, err
	}
	return t.next.RoundTrip(req)
}

// clientInForm names the client id in the form of the token requests it
// sends through next, where oauth2 names it in a Basic header without a
// secret. A client without a secret names itself in the form (RFC 6749,
// section 4.1.3), but the SDK leaves the style of the Client ID Metadata
// Document's client for oauth2 to find, and it tries the header first: the
// authorization code would be sent twice, and a server may take it once.
type clientInForm struct {
	id   string
	next http.RoundTripper
}

func (t clientInForm) RoundTrip(req *http.Request) (*http.Response, error) {
	// oauth2 escapes the two as a form does (RFC 6749, section 2.3.1).
	user, secret, ok := req.BasicAuth()
	if !ok || user != url.QueryEscape(t.id) || secret != "" || req.Method != http.MethodPost || req.Body == nil {
		return t.next.RoundTrip(req)
	}
	req, err := withForm(req, func(form url.Values) { form.Set("client_id", t.id) })
	if err != nil {
		return nil, err
	}
	req.Header.Del("Authorization")
	return t.next.RoundTrip(req)
}

// withForm returns a copy of req, a request with a form as its body, with
// the form as edit leaves it. It reads req's body to its end and closes it.
func withForm(req *http.Request, edit func(url.Values)) (*http.Request, error) {
	body, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, err
	}
	edit(form)
	encoded := form.Encode()
	req = req.Clone(req.Context())
	req.Body = io.NopCloser(strings.NewReader(encoded))
	req.ContentLength = int64(len(encoded))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(encoded)), nil }
	return req, nil
}
