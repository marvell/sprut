package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"strings"
	"text/tabwriter"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/marvell/sprut/internal/config"
	"github.com/marvell/sprut/internal/gateway"
)

func upstreamCommand(args, env []string, stdout, stderr io.Writer) *ucli.Command {
	commands := []*ucli.Command{
		addCommand(args, env, stdout, stderr),
		removeCommand(env, stdout, stderr),
		switchCommand(false, env, stdout, stderr),
		switchCommand(true, env, stdout, stderr),
		listCommand(env, stdout),
		loginCommand(env, stderr),
		logoutCommand(env, stdout, stderr),
	}
	// h and help are valid Upstream names, and urfave/cli's help
	// subcommand would take them. Every leaf drops it, list too, so that
	// none reads h or help differently; --help and -h stay.
	for _, c := range commands {
		c.HideHelpCommand = true
	}
	return &ucli.Command{
		Name:  "upstream",
		Usage: "manage the upstreams in the config",
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			return usageError(ctx, cmd, nil)
		},
		Commands: commands,
	}
}

func listCommand(env []string, stdout io.Writer) *ucli.Command {
	return &ucli.Command{
		Name: "list",
		Usage: "list every upstream in the config with its state and the state of its credentials; " +
			"starts no upstream and contacts no server, unless --check",
		Flags: []ucli.Flag{
			&ucli.BoolFlag{Name: "check", Usage: "start every enabled upstream, as serve would, and say whether it works; exit 1 if any does not"},
			startupTimeoutFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			c, err := config.Open(cmd.String("config"), config.LookupIn(env))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if len(c.Entries) == 0 {
				return nil
			}
			var check *gateway.StartOptions
			if cmd.Bool("check") {
				check = checkOptions(cmd, env)
			}
			reports := gateway.Reports(ctx, c.Entries, openAuths(env), check)
			if err := printReports(stdout, reports); err != nil {
				return err
			}
			if !gateway.AllWork(reports) {
				return ucli.Exit("", 1)
			}
			return nil
		},
	}
}

// printReports prints a table of reports to w, a row each, then a line for
// each of their notes. A column is as wide as its longest cell, so the
// cells hold only short words, but for TARGET: it is last, where a long one
// widens no other row. Whatever text can be long is a note.
func printReports(w io.Writer, reports []gateway.Report) error {
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "NAME\tSTATE\tAUTH\tTARGET")
	var below strings.Builder
	for _, r := range reports {
		e := r.Entry
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", e.Name, state(r), auth(r.Auth), orDash(target(e)))
		for _, note := range notes(r) {
			_, _ = fmt.Fprintf(&below, "%s: %s\n", e.Name, oneLine(note))
		}
	}
	if err := table.Flush(); err != nil {
		return err
	}
	if below.Len() == 0 {
		return nil
	}
	_, err := fmt.Fprintf(w, "\n%s", below.String())
	return err
}

// checkOptions are how cmd checks Upstreams, with their failures not
// logged: the caller reports them.
func checkOptions(cmd *ucli.Command, env []string) *gateway.StartOptions {
	return &gateway.StartOptions{
		Env:            env,
		StartupTimeout: cmd.Duration("startup-timeout"),
		Version:        version(),
		Log:            slog.New(slog.DiscardHandler),
	}
}

// health is how h fared, with the error if it failed.
func health(h *gateway.Health) string {
	switch h.State {
	case gateway.HealthWorks:
		return fmt.Sprintf("ok (%d tools)", h.Tools)
	case gateway.HealthNeedsLogin:
		return "needs login"
	}
	return "failed: " + oneLine(h.Err.Error())
}

// noCheckFlag is the --no-check of the commands that check the Upstream
// they write.
func noCheckFlag() *ucli.BoolFlag {
	return &ucli.BoolFlag{Name: "no-check", Usage: "don't start the upstream to check that it works"}
}

// checkWritten starts the Upstream called name in c, the Config just
// written, as list --check would, unless cmd has --no-check, and says how
// it fared: on stdout if it works, else on stderr with the remedy, if any.
// It checks nothing the Gateway wouldn't start. Whatever it finds, the
// Config stays written, so nothing it finds is an error.
func checkWritten(ctx context.Context, cmd *ucli.Command, c *config.Config, env []string, name string, stdout, stderr io.Writer) {
	if cmd.Bool("no-check") {
		return
	}
	e, err := c.Lookup(name)
	if err != nil || !e.Starts() {
		return
	}
	h := gateway.Check(ctx, *e.Upstream, openAuths(env), checkOptions(cmd, env))
	switch {
	case h.State == gateway.HealthWorks:
		_, _ = fmt.Fprintf(stdout, "upstream %q: %s\n", name, health(&h))
	case h.Remedy != "":
		_, _ = fmt.Fprintf(stderr, "upstream %q: %s; %s\n", name, health(&h), h.Remedy)
	default:
		_, _ = fmt.Fprintf(stderr, "warning: upstream %q: %s\n", name, health(&h))
	}
}

// oneLine is s with every run of whitespace, line breaks included, made
// one space.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// target is what the entry e runs or connects to, as the Config writes it.
func target(e config.Entry) string {
	if e.Transport == config.Stdio {
		return strings.Join(append([]string{e.Command}, e.Args...), " ")
	}
	return e.URL
}

// state is what list shows in STATE for r: how it fared if checked, else
// whether the Gateway starts it. Why not is in its notes.
func state(r gateway.Report) string {
	switch {
	case r.Health != nil && r.Health.State == gateway.HealthFailed:
		return "failed"
	case r.Health != nil:
		return health(r.Health)
	case r.Entry.Disabled:
		return "disabled"
	case r.Entry.Skipped != "":
		return "skipped"
	}
	return "enabled"
}

// auth is what list shows in AUTH for a: the state of the Credentials, or
// "-" where OAuth doesn't apply. Credentials that can't be read are one
// entry's problem, so they don't fail the list.
func auth(a gateway.AuthStatus) string {
	switch a.State {
	case gateway.AuthNotOAuth:
		return "-"
	case gateway.AuthNoCredentials:
		return "no credentials"
	case gateway.AuthDead:
		return "needs login"
	case gateway.AuthUnreadable:
		return "error"
	}
	return "logged in"
}

// notes are what list says below its table about r: why its STATE or AUTH
// is what it is, and when its Credentials will need a Login. An access token
// that sprut renews by itself needs no note, expired or not.
func notes(r gateway.Report) []string {
	var notes []string
	switch {
	case r.Health != nil && r.Health.State == gateway.HealthFailed:
		notes = append(notes, r.Health.Err.Error())
	case !r.Entry.Disabled && r.Entry.Skipped != "":
		notes = append(notes, r.Entry.Skipped)
	}
	switch a := r.Auth; {
	case a.State == gateway.AuthDead:
		notes = append(notes, a.Reason+"; "+a.Remedy)
	case a.State == gateway.AuthUnreadable:
		notes = append(notes, a.Err.Error())
	case a.State == gateway.AuthLoggedIn && !a.Renewable && !a.Expiry.IsZero():
		notes = append(notes, "the access token expires "+a.Expiry.Local().Format(time.RFC3339)+" and cannot be renewed")
	}
	return notes
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// warn prints to stderr the warnings c has about the Upstream name, just
// written.
func warn(stderr io.Writer, c *config.Config, name string) {
	for _, w := range c.Warnings {
		if w.Upstream == name {
			_, _ = fmt.Fprintf(stderr, "warning: upstream %q: %s\n", name, w.Message)
		}
	}
}

// restartHow is how the user restarts the sprut of a running Agent, as the
// notes say it. Agents name the step differently, and some have only the
// restart, so it names no Agent; README lists the steps of each.
const restartHow = "reconnect sprut in the agent, or restart the agent"

// changed reports a change to the Config: what changed on stdout, and on
// stderr that running Agents don't see it yet, and how they get to.
func changed(stdout, stderr io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(stdout, format+"\n", a...)
	_, _ = fmt.Fprintln(stderr, "note: running agents see this change only after their sprut restarts: "+restartHow)
}
