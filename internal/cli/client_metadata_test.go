package cli_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marvell/sprut/internal/mcptest"
)

const (
	// pagesURL is where GitHub Pages serves the repo's pages directory.
	pagesURL = "https://marvell.github.io/sprut/"
	// clientMetadataURL is sprut's client ID at an Authorization Server that
	// takes Client ID Metadata Documents. It is spelled out here, so that
	// changing it takes a decision: Credentials issued to it are renewed as
	// it, so its document must stay where it is for as long as any live.
	clientMetadataURL = pagesURL + "oauth/client-metadata.json"
)

// An Authorization Server like ElevenLabs's: it registers no client, and
// takes a Client ID Metadata Document.
func TestUpstreamLoginWithoutARegistrationEndpointUsesTheClientIDMetadataDocument(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	u.TakeMetadataClient(clientMetadataURL)
	u.NoRegistration()
	config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL}})
	env := []string{"XDG_STATE_HOME=" + t.TempDir()}

	mustLogin(t, u, env, config)
	if got := u.AuthorizedClient(); got != clientMetadataURL {
		t.Errorf("client_id of the authorization request = %q, want %q", got, clientMetadataURL)
	}
	// The code is sent once: a server may take it only once, whatever it
	// then says of the client.
	if n := u.CodeExchanges(); n != 1 {
		t.Errorf("code exchange requests = %d, want 1", n)
	}

	// Renewal names the same client, in the form and at the first try.
	u.RevokeAccessTokens()
	g := startGateway(t, config, env)
	g.wantEcho(t)
	g.closeAgent(t)
	refreshes := u.Refreshes()
	if len(refreshes) != 1 || refreshes[0].Get("client_id") != clientMetadataURL || refreshes[0].Has("client_secret") {
		t.Errorf("refreshes = %v, want one from client %q without a secret", refreshes, clientMetadataURL)
	}
}

func TestUpstreamLoginUsesTheClientIDMetadataDocumentRatherThanRegisterAClient(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	u.TakeMetadataClient(clientMetadataURL)
	config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL}})

	mustLogin(t, u, []string{"XDG_STATE_HOME=" + t.TempDir()}, config)
	if got := u.AuthorizedClient(); got != clientMetadataURL {
		t.Errorf("client_id of the authorization request = %q, want %q", got, clientMetadataURL)
	}
	if n := u.Registrations(); n != 0 {
		t.Errorf("client registrations = %d, want 0", n)
	}
}

func TestUpstreamLoginAsAPreRegisteredClientDoesNotUseTheClientIDMetadataDocument(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	u.TakeMetadataClient(clientMetadataURL)
	config := writeConfig(t, map[string]any{"fake": map[string]any{
		"url":   u.URL,
		"oauth": map[string]any{"clientId": mcptest.ClientID, "clientSecret": mcptest.ClientSecret},
	}})

	mustLogin(t, u, []string{"XDG_STATE_HOME=" + t.TempDir()}, config)
	if got := u.AuthorizedClient(); got != mcptest.ClientID {
		t.Errorf("client_id of the authorization request = %q, want the Config's, %q", got, mcptest.ClientID)
	}
}

// The document in pages/ is what an Authorization Server reads at
// clientMetadataURL, and holds a Login to.
func TestTheClientIDMetadataDocumentDescribesTheClientOfALogin(t *testing.T) {
	t.Parallel()
	path := filepath.Join("..", "..", "pages", filepath.FromSlash(strings.TrimPrefix(clientMetadataURL, pagesURL)))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		ClientID      string   `json:"client_id"`
		ClientName    string   `json:"client_name"`
		RedirectURIs  []string `json:"redirect_uris"`
		GrantTypes    []string `json:"grant_types"`
		ResponseTypes []string `json:"response_types"`
		AuthMethod    string   `json:"token_endpoint_auth_method"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if doc.ClientID != clientMetadataURL {
		t.Errorf("client_id = %q, want the URL it is served at, %q", doc.ClientID, clientMetadataURL)
	}
	if doc.ClientName != "sprut" {
		t.Errorf("client_name = %q, want %q", doc.ClientName, "sprut")
	}
	// A client without a secret; a refresh token is what serve renews with.
	if doc.AuthMethod != "none" {
		t.Errorf("token_endpoint_auth_method = %q, want %q", doc.AuthMethod, "none")
	}
	if want := []string{"authorization_code", "refresh_token"}; !slices.Equal(doc.GrantTypes, want) {
		t.Errorf("grant_types = %v, want %v", doc.GrantTypes, want)
	}
	if want := []string{"code"}; !slices.Equal(doc.ResponseTypes, want) {
		t.Errorf("response_types = %v, want %v", doc.ResponseTypes, want)
	}

	u := mcptest.StartOAuth(t)
	u.TakeMetadataClient(clientMetadataURL)
	config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL}})
	l := startLogin(t, 30*time.Second, []string{"XDG_STATE_HOME=" + t.TempDir()}, "fake", "--no-browser", "-c", config)
	link := l.mustAuthURL(t, u)
	redirect, err := url.Parse(link.Query().Get("redirect_uri"))
	if err != nil {
		t.Fatal(err)
	}
	// The port is the Login's own: a server matches a loopback redirect URI
	// whatever its port (RFC 8252, section 7.3).
	redirect.Host = redirect.Hostname()
	if !slices.Contains(doc.RedirectURIs, redirect.String()) {
		t.Errorf("redirect_uris = %v, want the Login's without its port, %q", doc.RedirectURIs, redirect)
	}
	if resp := l.do(t, http.MethodGet, link.String()); resp.StatusCode != http.StatusOK {
		t.Errorf("callback answered %s", resp.Status)
	}
	if code, _ := l.wait(t); code != 0 {
		t.Fatalf("upstream login exit code = %d, want 0", code)
	}
}
