package cli_test

import (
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

func TestUpstreamLoginStoresCredentialsThatServeSendsFromTheFirstRequest(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL}})
	state := t.TempDir()
	env := []string{"XDG_STATE_HOME=" + state}
	dir := filepath.Join(state, "sprut", "credentials")
	// Left open by something else: the Login closes it.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	stderr := mustLogin(t, u, env, config, "-v")
	if got, want := u.GrantTypes(), []string{"authorization_code", "refresh_token"}; !slices.Equal(got, want) {
		t.Errorf("registered grant types = %v, want %v", got, want)
	}
	if got := u.AppType(); got != "native" {
		t.Errorf("registered application_type = %q, want %q", got, "native")
	}
	wantMode(t, filepath.Join(state, "sprut"), os.ModeDir|0o700)
	wantMode(t, dir, os.ModeDir|0o700)
	wantMode(t, filepath.Join(dir, "fake.json"), 0o600)
	wantMode(t, filepath.Join(dir, "fake.lock"), 0o600)

	before := len(u.MCPAuth())
	g := startGateway(t, config, env, "-v")
	g.wantTools(t, "fake__echo", "fake__fail")
	g.wantEcho(t)
	g.closeAgent(t)

	served := u.MCPAuth()[before:]
	if len(served) == 0 {
		t.Fatal("the Upstream got no requests from serve")
	}
	for i, got := range served {
		if got != "Bearer "+mcptest.AccessToken {
			t.Errorf("request %d from serve: Authorization = %q, want the stored access token", i, got)
		}
	}
	wantNoSecrets(t, "upstream login stderr", stderr, mcptest.Secrets...)
	wantNoSecrets(t, "serve stderr", g.stderr.String(), mcptest.Secrets...)
}

func TestUpstreamLoginPrintsTheIssuerAndScopesBeforeTheURL(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL}})

	stderr := mustLogin(t, u, []string{"XDG_STATE_HOME=" + t.TempDir()}, config)
	at := authURLPattern(u.Base).FindStringIndex(stderr)
	before := stderr[:at[0]]
	for _, want := range []string{"authorization server: " + u.Base + "\n", "scopes: " + mcptest.Scope + "\n"} {
		if !strings.Contains(before, want) {
			t.Errorf("stderr before the authorization URL lacks %q:\n%s", want, stderr)
		}
	}
}

func TestUpstreamLoginEndsBySayingHowARunningAgentGetsTheUpstreamsTools(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL}})

	stderr := mustLogin(t, u, []string{"XDG_STATE_HOME=" + t.TempDir()}, config)
	want := `note: a running agent that started without upstream "fake" gets its tools only after its sprut restarts: reconnect sprut in the agent, or restart the agent` + "\n"
	if !strings.HasSuffix(stderr, want) {
		t.Errorf("stderr does not end with %q:\n%s", want, stderr)
	}
}

// The SDK refuses a discovery redirect to a private address unless the
// client decides on redirects itself; the fake's loopback address stands in
// for one.
func TestUpstreamLoginFollowsARedirectOfMetadataDiscoveryToAPrivateAddress(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	u.SlashIssuer()
	l := logInTo(t, u, 3600)
	g := startGateway(t, l.config, l.env)
	g.wantEcho(t)
	g.closeAgent(t)
}

// -v shows what was said to the Upstream and its Authorization Server: each
// request with its status, the bodies of discovery and registration, which
// carry no secret of sprut's, and of the rest only the challenge or error
// code.
func TestUpstreamLoginVerboseLogsEachHTTPExchangeWithoutSecrets(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL}})

	stderr := mustLogin(t, u, []string{"XDG_STATE_HOME=" + t.TempDir()}, config, "-v")

	for _, tc := range []struct {
		method, path string
		want         []string
		notWant      []string
	}{
		{"POST", "/mcp", []string{"status=401", "www_authenticate=", "oauth-protected-resource"}, []string{"request=", "response="}},
		{"GET", "/.well-known/oauth-protected-resource/mcp", []string{"status=200", `authorization_servers`}, nil},
		{"GET", "/.well-known/oauth-authorization-server", []string{"status=200", `registration_endpoint`}, nil},
		{"POST", "/register", []string{"status=201", `\"client_name\":\"sprut\"`, `\"client_secret\":\"<redacted>\"`}, nil},
		{"POST", "/token", []string{"status=200"}, []string{"request=", "response="}},
	} {
		line := exchangeLine(stderr, tc.method, u.Base+tc.path)
		if line == "" {
			t.Errorf("no exchange %s %s logged:\n%s", tc.method, tc.path, stderr)
			continue
		}
		for _, want := range tc.want {
			if !strings.Contains(line, want) {
				t.Errorf("exchange %s %s lacks %s:\n%s", tc.method, tc.path, want, line)
			}
		}
		for _, notWant := range tc.notWant {
			if strings.Contains(line, notWant) {
				t.Errorf("exchange %s %s has %s:\n%s", tc.method, tc.path, notWant, line)
			}
		}
	}
	wantNoSecrets(t, "upstream login stderr", stderr, mcptest.Secrets...)

	quiet := mustLogin(t, u, []string{"XDG_STATE_HOME=" + t.TempDir()}, config)
	if strings.Contains(quiet, "http exchange") {
		t.Errorf("without -v, stderr logs exchanges:\n%s", quiet)
	}
}

// exchangeLine returns the first line of stderr that logs an exchange of
// method with url, or "".
func exchangeLine(stderr, method, url string) string {
	for line := range strings.Lines(stderr) {
		if strings.Contains(line, `msg="http exchange"`) && strings.Contains(line, " method="+method+" ") &&
			strings.Contains(line, " url="+url+" ") {
			return line
		}
	}
	return ""
}

// A server that registers only the clients it knows refuses the rest, as
// Figma's does, with a bare 403; the user is told how to log in anyway.
func TestUpstreamLoginRefusedClientRegistrationSuggestsAPreregisteredClient(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	u.FailRegistration("403")
	config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL}})

	code, _, stderr := runSprut(t, []string{"XDG_STATE_HOME=" + t.TempDir()},
		"upstream", "login", "fake", "--no-browser", "-v", "-c", config)

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	for _, want := range []string{"client registration refused (HTTP 403)", "--oauth-client-id"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if line := exchangeLine(stderr, "POST", u.Base+"/register"); !strings.Contains(line, "status=403") {
		t.Errorf("registration exchange = %q, want it logged with status=403", line)
	}
	wantNoSecrets(t, "upstream login stderr", stderr, leakySecrets...)
}

// A server with no way for sprut to become its client by itself: the user
// is told the one way left.
func TestUpstreamLoginToAServerThatTakesNoClientOfSprutsSuggestsAPreregisteredClient(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	u.NoRegistration()
	config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL}})

	code, _, stderr := runSprut(t, []string{"XDG_STATE_HOME=" + t.TempDir()},
		"upstream", "login", "fake", "--no-browser", "-c", config)

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	for _, want := range []string{"registers no client and takes no Client ID Metadata Document", "--oauth-client-id"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}

func TestUpstreamLoginIgnoresCallbacksThatAreNotTheOneItWaitsFor(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL}})
	l := startLogin(t, 30*time.Second, []string{"XDG_STATE_HOME=" + t.TempDir()}, "fake", "--no-browser", "-c", config)
	link := l.mustAuthURL(t, u)
	callback, err := url.Parse(link.Query().Get("redirect_uri"))
	if err != nil {
		t.Fatal(err)
	}
	valid := callback.Query()
	valid.Set("code", mcptest.Code)
	valid.Set("state", link.Query().Get("state"))
	wrongState := callback.Query()
	wrongState.Set("code", mcptest.Code)
	wrongState.Set("state", "forged")

	for _, tc := range []struct {
		name, method, path, query string
	}{
		{"wrong path", http.MethodGet, "/other", valid.Encode()},
		{"wrong method", http.MethodPost, callback.Path, valid.Encode()},
		{"wrong state", http.MethodGet, callback.Path, wrongState.Encode()},
		{"wrong state with an error", http.MethodGet, callback.Path, "error=access_denied&state=forged"},
	} {
		target := *callback
		target.Path, target.RawQuery = tc.path, tc.query
		resp := l.do(t, tc.method, target.String())
		if resp.StatusCode < 400 {
			t.Errorf("%s: callback answered %s, want an error status", tc.name, resp.Status)
		}
		if l.exited() {
			code, _ := l.wait(t)
			t.Fatalf("%s: upstream login exited %d", tc.name, code)
		}
	}
	if resp := l.do(t, http.MethodGet, link.String()); resp.StatusCode != http.StatusOK {
		t.Errorf("the valid callback answered %s", resp.Status)
	}
	if code, _ := l.wait(t); code != 0 {
		t.Fatalf("upstream login exit code = %d, want 0", code)
	}
}

func TestUpstreamLoginChecksTheIssuerOfTheAuthorizationResponse(t *testing.T) {
	t.Parallel()
	const description = "fake-error-description-0b7c"
	for _, tc := range []struct {
		name      string
		advertise bool
		redirect  func(u *mcptest.OAuthUpstream) url.Values
		wantCode  int
	}{
		{"matching iss", false, func(u *mcptest.OAuthUpstream) url.Values {
			return url.Values{"code": {mcptest.Code}, "iss": {u.Base}}
		}, 0},
		{"mismatched iss", false, func(*mcptest.OAuthUpstream) url.Values {
			return url.Values{"code": {mcptest.Code}, "iss": {"https://evil.example"}}
		}, 1},
		{"error with a mismatched iss", false, func(*mcptest.OAuthUpstream) url.Values {
			return url.Values{"error": {"access_denied"}, "error_description": {description}, "iss": {"https://evil.example"}}
		}, 1},
		{"advertised iss missing from an error", true, func(*mcptest.OAuthUpstream) url.Values {
			return url.Values{"error": {"access_denied"}, "error_description": {description}}
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := mcptest.StartOAuth(t)
			if tc.advertise {
				u.AdvertiseIss()
			}
			u.RedirectWith(tc.redirect(u))
			config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL}})
			state := t.TempDir()

			l := startLogin(t, 30*time.Second, []string{"XDG_STATE_HOME=" + state}, "fake", "--no-browser", "-c", config)
			if link := l.authURL(t, u); link != nil {
				l.do(t, http.MethodGet, link.String())
			}

			code, stderr := l.wait(t)

			if code != tc.wantCode {
				t.Fatalf("upstream login exit code = %d, want %d", code, tc.wantCode)
			}
			if code == 0 {
				return
			}
			if _, err := os.Stat(filepath.Join(state, "sprut", "credentials", "fake.json")); err == nil {
				t.Error("Credentials were written")
			}
			if !strings.Contains(stderr, "issuer") {
				t.Errorf("stderr does not say the response's issuer is wrong:\n%s", stderr)
			}
			wantNoSecrets(t, "upstream login stderr", stderr, "access_denied", description, "evil.example")
		})
	}
}

// Only the test's deadline on the Login's context is short: the Login's
// own 5 minutes are the same error.
func TestUpstreamLoginWithoutACallbackTimesOutWithExit1(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL}})
	l := startLogin(t, 3*time.Second, []string{"XDG_STATE_HOME=" + t.TempDir()}, "fake", "--no-browser", "-c", config)
	l.mustAuthURL(t, u)

	code, stderr := l.wait(t)

	if code != 1 || !strings.Contains(stderr, "no callback from the browser") {
		t.Errorf("exit code = %d, want 1 saying no callback came", code)
	}
}

func TestServeSkipsOAuthUpstreamWithoutCredentialsWithALoginHint(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	config := writeConfig(t, map[string]any{
		"fake":  map[string]any{"url": u.URL},
		"other": mcptest.Stdio{}.Entry(t),
	})
	env := []string{"XDG_STATE_HOME=" + t.TempDir()}

	g := startGateway(t, config, env)
	g.wantTools(t, "other__echo", "other__fail")
	g.wantLogLine(t, "WARN", `msg="upstream failed; skipped"`, "upstream=fake", `hint="`+loginHint(config, "fake")+`"`)
	instructions := g.Agent.InitializeResult().Instructions
	if !strings.Contains(instructions, "- fake: ") || !strings.Contains(instructions, loginHint(config, "fake")) {
		t.Errorf("instructions do not list fake with the login hint:\n%s", instructions)
	}
	g.closeAgent(t)

	code, _, _ := runSprut(t, env, "serve", "--dry-run", "-c", config)
	if code != 1 {
		t.Errorf("--dry-run exit code = %d, want 1", code)
	}
}

// The Agent runs sprut with its own directory and environment, so the hint
// names the Config by an absolute path, quoted for the shell, unless it is
// where sprut looks by default.
func TestTheLoginHintNamesTheConfigAsAShellElsewhereFindsIt(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	upstreams := map[string]any{"fake": map[string]any{"url": u.URL}}
	state := "XDG_STATE_HOME=" + t.TempDir()

	spaced := filepath.Join(t.TempDir(), "my configs", "config.json")
	writeConfigAt(t, spaced, upstreams)
	configHome := t.TempDir()
	writeConfigAt(t, filepath.Join(configHome, "sprut", "config.json"), upstreams)
	abs := writeConfig(t, upstreams)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(wd, abs)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		env  []string
		args []string
		want string
	}{
		{name: "default location", env: []string{"XDG_CONFIG_HOME=" + configHome}, want: "run: sprut upstream login fake"},
		{name: "relative -c", args: []string{"-c", rel}, want: loginHint(abs, "fake")},
		{name: "SPRUT_CONFIG with a space", env: []string{"SPRUT_CONFIG=" + spaced}, want: loginHint("'"+spaced+"'", "fake")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			args := append([]string{"serve", "--dry-run"}, tc.args...)
			code, _, stderr := runSprut(t, append(tc.env, state), args...)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1", code)
			}
			if !strings.Contains(stderr, `hint="`+tc.want+`"`) {
				t.Errorf("stderr lacks the hint %q:\n%s", tc.want, stderr)
			}
		})
	}
}

// list shows no Credentials for an Upstream that is not an OAuth Upstream,
// and login, logout and serve, when it answers 401, all refuse it with the
// one reason why. The plain HTTP one is reached through a proxy, so that
// its URL can be on a host that is not a loopback address.
func TestAnUpstreamThatIsNotAnOAuthUpstreamIsRefusedForTheSameReasonEverywhere(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	for _, tc := range []struct {
		name   string
		entry  map[string]any
		reason string
		// whether serve gets a 401 from it
		asks bool
	}{
		{"stdio", mcptest.Stdio{}.Entry(t), "uses stdio, and OAuth is only for HTTP upstreams", false},
		{"static header", map[string]any{"url": u.URL, "headers": map[string]any{"authorization": "Bearer x"}}, "sends an Authorization header from the config, so it does not use OAuth", true},
		{"plain HTTP", map[string]any{"url": "http://remote.invalid/mcp"}, "OAuth requires HTTPS", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			config := writeConfig(t, map[string]any{"up": tc.entry})
			state := t.TempDir()
			env := []string{"HTTP_PROXY=" + u.Base, "XDG_STATE_HOME=" + state}

			code, stdout, _ := runSprut(t, env, "upstream", "list", "-c", config)
			if code != 0 {
				t.Errorf("list: exit code = %d, want 0", code)
			}
			wantRows(t, stdout, `^up +\S+ +.+ +enabled +-$`)
			for _, args := range [][]string{{"login", "--no-browser"}, {"logout"}} {
				code, _, stderr := runSprut(t, env, append(append([]string{"upstream"}, args...), "up", "-c", config)...)
				if want := `upstream "up": ` + tc.reason; code != 1 || !strings.Contains(stderr, want) {
					t.Errorf("%s: exit code = %d, stderr = %q; want 1 saying %q", args[0], code, stderr, want)
				}
			}
			if _, err := os.Stat(filepath.Join(state, "sprut", "credentials", "up.json")); err == nil {
				t.Error("Credentials were written")
			}
			if tc.asks {
				g := startGateway(t, config, env)
				g.wantTools(t)
				g.wantLogLine(t, "WARN", `msg="upstream failed; skipped"`, "upstream=up", tc.reason)
				g.closeAgent(t)
			}
		})
	}
}

func TestUpstreamLoginExits1ForAnUpstreamThatNeverAsksForAuthorization(t *testing.T) {
	t.Parallel()
	config := writeConfig(t, map[string]any{"up": map[string]any{"url": mcptest.StartHTTP(t, "").URL}})
	state := t.TempDir()

	code, _, stderr := runSprut(t, []string{"XDG_STATE_HOME=" + state}, "upstream", "login", "up", "--no-browser", "-c", config)

	if code != 1 || !strings.Contains(stderr, "did not ask for authorization") {
		t.Errorf("exit code = %d, want 1 saying it did not ask for authorization", code)
	}
	if strings.Contains(stderr, "note:") {
		t.Errorf("a failed Login prints the note of a finished one:\n%s", stderr)
	}
	if _, err := os.Stat(filepath.Join(state, "sprut", "credentials", "up.json")); err == nil {
		t.Error("Credentials were written")
	}
}

func TestUpstreamLoginToADisabledUpstreamStoresCredentialsItUsesOnceEnabled(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	config := writeConfig(t, map[string]any{"fake": map[string]any{"url": u.URL, "disabled": true}})
	l := loginAs(t, u, t.TempDir(), config, "fake")

	code, stdout, stderr := runSprut(t, l.env, "upstream", "enable", "fake", "-c", config)
	if code != 0 || !strings.Contains(stdout, `upstream "fake": ok (2 tools)`) {
		t.Errorf("enable: exit code = %d, stdout = %q, stderr = %q; want 0 and the Upstream ok", code, stdout, stderr)
	}
}
