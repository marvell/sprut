package cli_test

import (
	"regexp"
	"testing"

	"github.com/marvell/sprut/internal/mcptest"
)

// What each AUTH cell says is gateway.Reports's to decide; this checks
// the cells of Credentials from a real Login, which hold secrets.
func TestUpstreamListReportsTheCredentialsOfEachOAuthUpstream(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	state := t.TempDir()
	config := writeConfig(t, map[string]any{
		"valid": map[string]any{"url": u.URL},
		"dead":  map[string]any{"url": u.URL},
	})
	loginAs(t, u, state, config, "valid")
	loginAs(t, u, state, config, "dead").makeDead(t)

	code, stdout, _ := runSprut(t, []string{"XDG_STATE_HOME=" + state}, "upstream", "list", "-c", config)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	wantRows(t, stdout,
		`^dead +enabled +needs login +\S+$`,
		`^valid +enabled +logged in +\S+$`,
		`^$`,
		`^dead: the credentials expired and cannot be renewed; `+regexp.QuoteMeta(loginHint(config, "dead"))+`$`,
	)
	wantNoSecrets(t, "upstream list stdout", stdout, mcptest.Secrets...)
}

// Credentials that can't be located are each OAuth Upstream's problem, as
// any that can't be read are, and an Upstream that isn't one has none.
func TestUpstreamListWithoutAHomeDirectorySaysSoForEachOAuthUpstream(t *testing.T) {
	t.Parallel()
	config := writeConfig(t, map[string]any{
		"oauth": map[string]any{"url": "https://oauth.invalid/mcp"},
		"local": mcptest.Stdio{}.Entry(t),
	})

	code, stdout, _ := runSprut(t, nil, "upstream", "list", "-c", config)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	wantRows(t, stdout,
		`^local +enabled +- +\S`,
		`^oauth +enabled +error +\S+$`,
		`^$`,
		`^oauth: cannot locate the credentials: HOME is not set$`,
	)
}

func TestUpstreamListCheckReportsWhetherEachHTTPUpstreamWorksBeforeAndAfterALogin(t *testing.T) {
	t.Parallel()
	u := mcptest.StartOAuth(t)
	plain := mcptest.StartHTTP(t, "")
	state := t.TempDir()
	env := []string{"XDG_STATE_HOME=" + state}
	config := writeConfig(t, map[string]any{
		"oauth": map[string]any{"url": u.URL},
		"plain": map[string]any{"url": plain.URL},
	})

	code, stdout, _ := runSprut(t, env, "upstream", "list", "--check", "-c", config)
	if code != 1 {
		t.Errorf("before the Login: exit code = %d, want 1", code)
	}
	wantRows(t, stdout,
		`^oauth +needs login +no credentials +\S+$`,
		`^plain +ok \(2 tools\) +no credentials +\S+$`,
	)

	loginAs(t, u, state, config, "oauth")
	code, stdout, _ = runSprut(t, env, "upstream", "list", "--check", "-c", config)
	if code != 0 {
		t.Errorf("after the Login: exit code = %d, want 0", code)
	}
	wantRows(t, stdout,
		`^oauth +ok \(2 tools\) +logged in +\S+$`,
		`^plain +ok \(2 tools\) +no credentials +\S+$`,
	)
	wantNoSecrets(t, "upstream list --check stdout", stdout, mcptest.Secrets...)
}

func TestUpstreamListCheckReportsAnUpstreamThatRejectsItsCredentialsAsNeedingALogin(t *testing.T) {
	t.Parallel()
	l := logIn(t, 3600)
	l.RevokeAccessTokens()
	l.FailRefresh("invalid_grant")

	code, stdout, _ := runSprut(t, l.env, "upstream", "list", "--check", "-c", l.config)
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	wantRows(t, stdout, `^fake +needs login +logged in +\S+$`)
}

// wantRows checks that the lines that sprut upstream list printed to
// stdout after the header of its table match want, in order: the rows and,
// if it has notes, an empty line and the notes.
func wantRows(t *testing.T, stdout string, want ...string) {
	t.Helper()
	got := lines(stdout)
	if len(got) != len(want)+1 || !regexp.MustCompile(`^NAME +STATE +AUTH +TARGET$`).MatchString(got[0]) {
		t.Fatalf("stdout = %q, want a header and %d lines", stdout, len(want))
	}
	for i, pattern := range want {
		if !regexp.MustCompile(pattern).MatchString(got[i+1]) {
			t.Errorf("line %d = %q, want it to match %q", i, got[i+1], pattern)
		}
	}
}

func TestUpstreamListCheckStartsUpstreamsConcurrently(t *testing.T) {
	t.Parallel()
	// Each Upstream waits for all three to be running before it answers, so
	// checked one after another the first would time out.
	meet := mcptest.Stdio{Rendezvous: &mcptest.Rendezvous{N: 3, Dir: t.TempDir()}}
	config := writeConfig(t, map[string]any{
		"one":   meet.Entry(t),
		"two":   meet.Entry(t),
		"three": meet.Entry(t),
	})

	code, stdout, _ := runSprut(t, []string{"XDG_STATE_HOME=" + t.TempDir()}, "upstream", "list", "--check", "--startup-timeout", "5s", "-c", config)

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	wantRows(t, stdout,
		`^one +ok \(2 tools\) +- +\S`,
		`^three +ok \(2 tools\) +- +\S`,
		`^two +ok \(2 tools\) +- +\S`,
	)
}
