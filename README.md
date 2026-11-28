# sprut

[![Release](https://img.shields.io/github/v/release/marvell/sprut)](https://github.com/marvell/sprut/releases)
[![CI](https://github.com/marvell/sprut/actions/workflows/ci.yml/badge.svg)](https://github.com/marvell/sprut/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/marvell/sprut.svg)](https://pkg.go.dev/github.com/marvell/sprut)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Set up your MCP servers once. Use them from every AI Agent.**

You use Claude Code, and Codex, and Cursor. Each keeps its own list of MCP servers in its own format, so adding a server means editing three files, logging in to Notion three times, and watching the lists drift apart.

sprut is an MCP Gateway (an MCP proxy, or aggregator) that ends this. You list your MCP servers once, in one Config file, and give each Agent a single MCP server entry: `sprut serve`. Every Agent then sees all of your MCP servers' tools.

```
Claude Code ── sprut serve ──┐            ┌── memory  (stdio)
Codex       ── sprut serve ──┼── Config ──┼── github  (HTTP)
Cursor      ── sprut serve ──┘            └── linear  (HTTP + OAuth)
```

## Why sprut

- **One place for every server.** `sprut upstream add` writes it into the Config, checks that it starts, and every Agent gets it on its next restart.
- **Paste snippets as they are.** The Config uses the `mcpServers` JSON shape that MCP READMEs already show.
- **Share MCP servers between Claude Code, Codex and Cursor.** Every Agent connected to sprut gets the same servers, with nothing to keep in sync.
- **Log in once.** OAuth for HTTP Upstreams such as Notion, Linear or Atlassian: run `sprut upstream login` once, and every Agent's sprut keeps the tokens renewed.
- **No name clashes.** Tools are exposed as `<upstream>__<tool>`, so tools from different Upstreams never collide.
- **One broken server breaks nothing else.** An Upstream that fails to start is skipped with a log line; the rest keep working.
- **Secrets stay out of the file.** `${VAR}` references are filled in from the environment when sprut runs.
- **Nothing running in the background.** One static binary; each Agent runs its own `sprut serve` over stdio, with no daemon and no open port.
- **Chain tools without filling the context.** With [Code mode](#code-mode), an Agent runs a Script that calls tools, filters and joins their results inside sprut, and gets back only what it prints or returns.
- **Old and new MCP alike.** stdio and Streamable HTTP Upstreams; legacy and modern (`2026-07-28`) MCP Agents and Upstreams work in any combination.

## Quick start

```sh
# 1. Install
brew install marvell/tap/sprut

# 2. Add your MCP servers
sprut upstream add memory -- npx -y @modelcontextprotocol/server-memory
sprut upstream add linear https://mcp.linear.app/mcp
sprut upstream login linear

# 3. Connect an Agent (Claude Code here; others below)
claude mcp add --scope user sprut -- sprut serve
```

That's it: Claude Code now has `memory__*` and `linear__*` tools. Connect [Codex, Cursor, VS Code and others](#add-sprut-to-your-agents) the same way, and they share the same servers and the same Login. `sprut upstream list --check` shows at any time which servers work.

## Install

With Homebrew, on macOS or Linux:

```sh
brew install marvell/tap/sprut
```

From source (Go 1.27 or later):

```sh
go install github.com/marvell/sprut@latest
```

Or download a prebuilt binary for linux or darwin (amd64, arm64) from [GitHub Releases](https://github.com/marvell/sprut/releases) and put `sprut` on your `PATH`.

Check it:

```sh
sprut --version
```

## Config

sprut reads the first of these that is set:

1. `-c PATH` (or `--config PATH`), a global flag that goes before or after the command: `sprut -c PATH serve` or `sprut serve -c PATH`;
2. `$SPRUT_CONFIG`;
3. `$XDG_CONFIG_HOME/sprut/config.json`;
4. `~/.config/sprut/config.json`.

```json
{
  "mcpServers": {
    "memory": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-memory"]
    },
    "github": {
      "url": "https://api.githubcopilot.com/mcp/",
      "headers": { "Authorization": "Bearer ${GITHUB_TOKEN}" }
    },
    "postgres": {
      "command": "uvx",
      "args": ["postgres-mcp"],
      "env": { "DATABASE_URI": "${DATABASE_URI}" },
      "disabled": true
    }
  }
}
```

Each key under `mcpServers` names an Upstream. It must match `^[a-z0-9-]+$`, and it becomes the prefix of that Upstream's tools (`memory__read_graph`).

| Field | Meaning |
| --- | --- |
| `command`, `args`, `env` | A stdio Upstream. It runs with sprut's environment plus `env`. |
| `url`, `headers` | A Streamable HTTP Upstream, with static headers. |
| `oauth` | Optional, HTTP only: `clientId`, `clientSecret` and `scopes` for [OAuth](#oauth). |
| `type` | Optional: `stdio` or `http`. Inferred from `command` or `url` when absent. `sse` is not supported, and such an Upstream is skipped. |
| `disabled` | `true` turns the Upstream off without deleting it. |

`${VAR}` in `args`, `env`, `url`, `headers` and the `oauth` fields is replaced from sprut's environment, so secrets stay out of the file. If a variable is unset, sprut skips that Upstream with a warning instead of substituting an empty string. Any other field is ignored with a warning.

## Add an Upstream

`sprut upstream add` writes an Upstream into the Config, so you don't edit JSON by hand. A stdio Upstream is its command after `--`; an HTTP one is its `http://` or `https://` URL:

```console
$ sprut upstream add memory -- npx -y @modelcontextprotocol/server-memory
added upstream "memory"
note: running agents see this change only after their sprut restarts: reconnect sprut in the agent, or restart the agent
upstream "memory": ok (9 tools)
$ sprut upstream add linear https://mcp.linear.app/mcp
added upstream "linear"
note: running agents see this change only after their sprut restarts: reconnect sprut in the agent, or restart the agent
upstream "linear": needs login; run: sprut upstream login linear
```

Flags set the rest of the Upstream's fields:

| Flag | Field |
| --- | --- |
| `-e`, `--env KEY=VALUE` | `env` of a stdio Upstream. Repeat it for each variable. |
| `-H`, `--header 'Name: value'` | `headers` of an HTTP Upstream, in the form `curl` takes. Repeat it for each header. |
| `--oauth-client-id`, `--oauth-client-secret` | `oauth.clientId` and `oauth.clientSecret` of an HTTP Upstream: a pre-registered [OAuth](#oauth) client. A secret needs a client ID. |
| `--oauth-scope` | `oauth.scopes` of an HTTP Upstream. Repeat it for each scope; without it, `scopes` is not written. |
| `--disabled` | `"disabled": true`: the Upstream is added switched off. |

Two more flags shape the [check](#the-check-after-add-and-enable) that follows the write: `--no-check` skips it, and `--startup-timeout` (default `30s`) bounds it.

A flag that doesn't apply to the Upstream's Transport, such as `-H` on a stdio Upstream, is a usage error rather than a field `sprut serve` would ignore.

Write a secret as a `'${VAR}'` reference, in single quotes so that your shell leaves it alone: it goes into the Config as typed, keeping it out of the file and your shell history, and is replaced from sprut's environment when it runs. Every value, the URL included, is written as typed:

```console
$ sprut upstream add github https://api.githubcopilot.com/mcp/ -H 'Authorization: Bearer ${GITHUB_TOKEN}'
$ sprut upstream add postgres -e 'DATABASE_URI=${DATABASE_URI}' -- uvx postgres-mcp
```

If there is no Config, `add` creates it where `sprut serve` reads it, readable only by you (file `0600`, directory `0700`); an existing Config keeps its mode. Before writing, it checks the result with the same parser `sprut serve` uses: a mistake such as an invalid name exits 1 and leaves the file as it was, while a warning such as an unset variable is printed and the Upstream is added anyway. It refuses to change a Config that already has errors. A name that is already in the Config fails; `--force` replaces that Upstream, keeping its place. The rest of the Config is kept as you wrote it, including fields and keys sprut doesn't know, but re-indented with two spaces. The file is replaced atomically, so an interrupted `add` never leaves it half-written; a Config that is a symlink is written at its target.

Running `sprut serve` processes read the Config only when they start, so a running Agent sees the change once its sprut restarts: [reconnect sprut in the Agent](#restart-sprut-in-a-running-agent), or restart the Agent.

### The check after add and enable

Once the Config is written, `add` starts the new Upstream as [`sprut upstream list --check`](#list-your-upstreams) would, lists its tools and stops it again, so you learn at once whether it works. `ok (N tools)` goes to stdout. An [OAuth](#oauth) Upstream without Credentials it can use gets `needs login` and the command that [logs in](#log-in) on stderr; `add` never starts a Login itself. Any other failure is a warning on stderr. None of them undoes the write or changes the exit status, which stays 0: an Upstream whose variables are set only where your Agents run can still be added.

Only the Upstream just written is checked, and only if `sprut serve` would start it: not one added with `--disabled` or skipped for an unset variable. Each check gets `--startup-timeout` (default `30s`). `--no-check` skips it, to add Upstreams offline or in bulk. [`enable`](#disable-and-enable-an-upstream) checks the Upstream it switches on the same way, and takes the same two flags.

## Remove an Upstream

`sprut upstream remove` deletes an Upstream from the Config, along with the [Credentials](#where-credentials-live) stored for it, so that no token of it is left on disk:

```console
$ sprut upstream remove linear
removed upstream "linear" and deleted its credentials
note: running agents see this change only after their sprut restarts: reconnect sprut in the agent, or restart the agent
```

It keeps the rest of the Config as [`add`](#add-an-upstream) does, and refuses to change a Config that already has errors. A name that is not in the Config, or a missing Config, exits 1 and creates no file. The Credentials are deleted only once the Config is saved.

## Disable and enable an Upstream

`sprut upstream disable` switches an Upstream off without removing it from the Config, by writing `"disabled": true` on its entry; `sprut upstream enable` switches it back on by removing that field:

```console
$ sprut upstream disable postgres
disabled upstream "postgres"
note: running agents see this change only after their sprut restarts: reconnect sprut in the agent, or restart the agent
$ sprut upstream enable postgres
enabled upstream "postgres"
note: running agents see this change only after their sprut restarts: reconnect sprut in the agent, or restart the agent
upstream "postgres": ok (18 tools)
```

sprut doesn't check a disabled entry, so it may be broken; `enable` checks it with the same parser `sprut serve` uses, and refuses one with errors, exiting 1 and leaving the file as it was. Once it is switched on, `enable` [checks the Upstream](#the-check-after-add-and-enable) as `add` does, unless `--no-check`. Switching an Upstream to the state it is already in succeeds, leaves the file alone and checks nothing. Both keep the rest of the Config as [`add`](#add-an-upstream) does, and refuse to change a Config that already has errors. A name that is not in the Config, or a missing Config, exits 1 and creates no file.

## List your Upstreams

`sprut upstream list` shows every Upstream in the Config, in Config order:

```console
$ sprut upstream list
NAME      TRANSPORT  TARGET                                      STATE                                AUTH
memory    stdio      npx -y @modelcontextprotocol/server-memory  enabled                              -
github    http       https://api.githubcopilot.com/mcp/          skipped: unset variable GITHUB_TOKEN  -
linear    http       https://mcp.linear.app/mcp                  enabled                              logged in, access token expires 2026-10-08T21:10:00+03:00, renewable
postgres  stdio      uvx postgres-mcp                            disabled                             -
```

`TARGET` is the command and its args, or the URL, as the Config writes them, with `${VAR}` references left in. `STATE` says whether `sprut serve` starts the Upstream: `enabled`, `disabled`, or `skipped` and why. `AUTH` is the state of an [OAuth](#oauth) Upstream's Credentials, and `-` for an Upstream that does not use OAuth, or one skipped before sprut can tell; Credentials that can't be read show the error there. It is offline: it starts no Upstream and contacts no server, so Credentials that the server has revoked still read as logged in until a request finds out. An empty or missing Config lists nothing.

`--check` also starts every enabled Upstream at once, as `sprut serve` would, lists its tools and stops it again. In `STATE`, `enabled` becomes `ok (N tools)`, `needs login` (an [OAuth](#oauth) Upstream without Credentials it can use: none, dead ones, or ones the server rejects), or `failed:` and the error; disabled and skipped Upstreams are not started. Each Upstream gets `--startup-timeout` (default `30s`) to start. It exits 1 if any enabled Upstream failed or needs a Login, and 0 otherwise, so it works in scripts:

```console
$ sprut upstream list --check
NAME      TRANSPORT  TARGET                                      STATE                                AUTH
memory    stdio      npx -y @modelcontextprotocol/server-memory  ok (9 tools)                         -
github    http       https://api.githubcopilot.com/mcp/          skipped: unset variable GITHUB_TOKEN  -
linear    http       https://mcp.linear.app/mcp                  needs login                          no credentials
postgres  stdio      uvx postgres-mcp                            disabled                             -
```

The Upstreams' own logs are not shown; [`sprut serve --dry-run`](#check-your-config) shows them.

## Add sprut to your Agents

Each Agent runs `sprut serve` as a stdio MCP server. To give one Agent a different set of Upstreams, add `-c PATH` to its `args`.

**Claude Code**

```sh
claude mcp add --scope user sprut -- sprut serve
```

**Codex** (`~/.codex/config.toml`)

```toml
[mcp_servers.sprut]
command = "sprut"
args = ["serve"]
```

**Cursor** (`~/.cursor/mcp.json`), **Gemini CLI** (`~/.gemini/settings.json`), **Claude Desktop** (`claude_desktop_config.json`), and others using the same shape:

```json
{
  "mcpServers": {
    "sprut": {
      "command": "sprut",
      "args": ["serve"]
    }
  }
}
```

**VS Code** (`.vscode/mcp.json`)

```json
{
  "servers": {
    "sprut": {
      "type": "stdio",
      "command": "sprut",
      "args": ["serve"]
    }
  }
}
```

If the Agent does not find `sprut` on its `PATH`, use the binary's absolute path as the command.

### Restart sprut in a running Agent

A running `sprut serve` keeps the Upstreams it started with. It sees a change to the Config, or starts an Upstream it skipped for want of a [Login](#log-in), only when it starts again. Restarting the Agent does that, and some Agents can restart sprut alone, which keeps the conversation:

- **Claude Code**: run `/mcp`, select sprut and reconnect it.
- **Other Agents**: restart the one MCP server if the Agent has a way to, or else the Agent.

## Code mode

An Agent that needs data from several tools, or from one tool many times, calls them one by one, and every result passes through its context only to be copied into the next call: 50 issues read to pick five, one model turn per project in a loop, two Upstreams' results joined by eye. That costs tokens and turns, and the model gets worse on large results.

Code mode lets the Agent send a Script instead: a JavaScript program that calls Namespaced tools, chains and filters their results inside sprut, and returns only what the Agent needs.

### Turn it on

Code mode is off by default. Add `--code-mode` to one Agent's `sprut serve` line. In Claude Code, replace the entry from the [Quick start](#quick-start):

```sh
claude mcp remove --scope user sprut
claude mcp add --scope user sprut -- sprut serve --code-mode
```

That Agent then gets one more tool, `execute`, next to the Namespaced tools. They work as before. sprut's instructions to the Agent say when a Script beats direct calls (a step that chains calls, fans one out over many items, or brings back much more than it needs), because an Agent that loads tool descriptions on demand sees only `execute`'s name until then. They say so only when some Upstream started with a tool. Code mode is per Agent, not in the Config, so that an Agent with a code mode of its own, such as Codex or Claude Code with its Code Mode turned on, doesn't get a second one nested inside it: leave the flag off there.

### Scripts

A Script is the body of an async function, so `await` works at the top level. `call("<upstream>__<tool>", args)` calls a Namespaced tool by the name the Agent sees it under, and returns a Promise of its result: the tool's `structuredContent`, else the JSON value of its one text block (or the text itself, if it isn't JSON), else its `content` array. A result with `isError` throws, so `try`/`catch` handles it. What the Script prints with `console.log`, `console.error` or `console.warn`, followed by the JSON of the value it returns (unless `undefined`), is `execute`'s result:

```js
const { issues } = await call("linear__list_issues", { assignee: "me", state: "In Progress" });
const threads = await Promise.all(
  issues.map((issue) => call("linear__list_comments", { issueId: issue.id })),
);
issues.forEach((issue, n) => {
  const count = threads[n].comments.length;
  if (count > 0) console.log(`${issue.id}: ${issue.title} (${count} comments)`);
});
```

Calls inside `Promise.all` run in parallel, up to 8 at a time. A call the Script doesn't await is still made in full before `execute` answers, but its failure goes unreported. A Script that fails to parse, throws or runs past a limit returns an error result with the message and its line, then the output printed so far; the writes it made before failing stand, and its calls still running are cancelled. Cancelling `execute` stops the Script and cancels its calls still in flight. Under `-v`, each call a Script makes is logged like a direct call, marked as coming from `execute`.

### Approving a Script approves its calls

A Script can call every Namespaced tool, those that write or delete included; `execute`'s description lists them by Upstream. Your Agent approves the Script as a whole, from its code: the rules you set in the Agent for a single tool, such as asking before `linear__save_issue`, don't apply to that tool's calls from a Script. So allowing `execute` without asking allows every write in every Upstream. Keep `execute` on ask if you want to read a Script before it writes ([ADR-0006](docs/adr/0006-scripts-call-every-tool.md)).

`execute` is annotated `destructiveHint: true`, so an Agent that asks about writes asks about each Script, one that only reads included. With `--audit`, each call a Script makes is written to the [Audit log](#audit-log) with the number of its Script.

### What a Script cannot do

A Script has no network, no filesystem, no timers, no `require` and no access to Credentials: its only way out is `call`. Each Script starts in a fresh VM, so nothing is kept between runs. Scripts are plain JavaScript, not TypeScript.

### Limits

| Limit | Value |
| --- | --- |
| Wall time | 50 s, below Codex's 60-second tool timeout |
| Memory | 64 MB |
| Calls | 100 per Script; the next one throws |
| Calls in flight | 8; the others wait their turn |
| Call depth | about 5,000 nested function calls |
| Output | 40,000 characters; the rest is cut, with a line saying how much |

The limits are fixed.

## Audit log

`sprut serve --audit` writes an Audit log: every tool call and Script of the Agent's session, with how long it took, how it ended and how many bytes went each way, to measure what [Code mode](#code-mode) saves. Add the flag to one Agent's `sprut serve` line, with or without `--code-mode`. Each session gets its own file, named by the Agent's MCP client name and the time sprut started:

```
~/.local/state/sprut/audit/claude-code/2026-11-07T14-03-22.jsonl
```

(`$XDG_STATE_HOME/sprut/audit/...` if that is set.) Each line is one JSON event:

```jsonl
{"ts":"2026-11-07T14:03:25.120+03:00","type":"session","sprut":"v0.4.0","agent":"claude-code","agent_version":"2.1.0","protocol":"2025-06-18","code_mode":true}
{"ts":"2026-11-07T14:03:31.402+03:00","type":"call","tool":"linear__get_issue","upstream":"linear","script":null,"ms":412,"outcome":"ok","args_bytes":21,"result_bytes":5120}
{"ts":"2026-11-07T14:03:40.011+03:00","type":"call","tool":"linear__list_comments","upstream":"linear","script":1,"ms":230,"outcome":"ok","args_bytes":24,"result_bytes":8730}
{"ts":"2026-11-07T14:03:40.230+03:00","type":"script","script":1,"ms":1840,"outcome":"ok","calls":12,"code":"const { issues } = await call(...)...","code_bytes":610,"result_bytes":900}
```

- `call` is a Namespaced tool call that reached an Upstream. `script` is the number of the Script that made it, or `null` for a direct call.
- `script` is one `execute`: its code, how many calls it made, and the size of what it gave back to the Agent.
- `outcome` is `ok`, `error` (with an `error` field: the message, cut to 1000 characters) or `cancelled`.
- `result_bytes` is the size of the result's JSON as a direct call sends it to the Agent, also for a call made from a Script. So the sum of a Script's calls' `result_bytes`, minus its own, is roughly how much it kept out of the Agent's context.

Arguments and results are never written, only their sizes; a Script's code is. The directories are readable only by you. Nothing is rotated or deleted. If the Audit log can't be written, `serve` logs one `audit log disabled` error and keeps serving without it.

## Check your Config

`--dry-run` starts every Upstream exactly as a real run would and logs the same lines, then shuts them down. It exits 0 if every enabled Upstream started, and 1 if any failed:

```console
$ sprut serve --dry-run
time=... level=WARN msg="unset variable GITHUB_TOKEN; upstream skipped" upstream=github
time=... level=INFO msg="config loaded" path=/home/me/.config/sprut/config.json upstreams=1
time=... level=INFO msg="upstream ready" upstream=memory tools=9 protocol=2025-06-18 duration=812ms
time=... level=INFO msg="gateway started" ready=1 failed=0 tools=9
```

Logs always go to stderr in logfmt, and stdout carries only MCP traffic. `-v` adds DEBUG lines: every Namespaced tool and every tool call. Each Upstream gets `--startup-timeout` (default `30s`) to start.

## OAuth

An HTTP Upstream with no `Authorization` header uses OAuth when the server asks for it by answering 401, so a snippet with only a `url` works unchanged:

```json
{
  "mcpServers": {
    "linear": { "url": "https://mcp.linear.app/mcp" }
  }
}
```

OAuth runs only over HTTPS, or plain HTTP to a loopback address (`localhost`, `127.0.0.1`, `::1`).

A Login needs a client that the authorization server knows. sprut takes the first of these that applies:

1. The client that the Config names in [`oauth.clientId`](#the-oauth-object).
2. Its Client ID Metadata Document, if the server takes those. The client ID is then the document's URL, `https://marvell.github.io/sprut/oauth/client-metadata.json`, which the server reads; the document is [`pages/oauth/client-metadata.json`](pages/oauth/client-metadata.json).
3. A client that it registers with Dynamic Client Registration, a new one at each Login.

### Log in

`sprut serve` never opens a browser. Log in once per Upstream:

```console
$ sprut upstream login linear
Logging in to linear.
  authorization server: https://...
  scopes: ...

Opening this URL in your browser; if it does not open, open it yourself:

  https://mcp.linear.app/authorize?...
```

sprut prints the authorization server and the scopes it requests before the URL, and waits up to 5 minutes for the browser to come back to it on `http://127.0.0.1:<port>/callback`. Running `sprut serve` processes pick up the new Credentials at their next request, without a restart. An Upstream that was skipped at startup is different: its tools appear only once that Agent's sprut restarts, which the note that ends a Login says, so [reconnect sprut in the Agent](#restart-sprut-in-a-running-agent), or restart the Agent.

**Over ssh**, `--no-browser` only prints the URL. The callback goes to the machine sprut runs on, so forward its port: start the Login, note the port in the URL's `redirect_uri`, and in another terminal run `ssh -L <port>:127.0.0.1:<port> <host>` before opening the URL in your local browser.

**When a Login fails**, `-v` logs each HTTP exchange at DEBUG: method, URL and status, the `WWW-Authenticate` challenge, the bodies of discovery and Dynamic Client Registration, and of any other error response only its OAuth error code. No secret is logged: URL queries, client secrets and tokens are redacted, and token requests are logged without their bodies. A server that registers only the clients it knows, such as Figma's, refuses registration with a 401 or 403; log in to it as a pre-registered client (`oauth.clientId`). The same goes for a server that neither registers clients nor takes a Client ID Metadata Document, and the error says so.

### Log out

```console
$ sprut upstream logout linear
linear: logged out
```

`sprut upstream logout` deletes the Credentials; every running `sprut serve` stops sending them at its next request. It does not revoke the tokens at the server. [`sprut upstream list`](#list-your-upstreams) shows the state of every OAuth Upstream's Credentials in its `AUTH` column.

When Credentials die (the server rejects the refresh token, or there is none and the access token expired), the Upstream's tool calls return an error naming `sprut upstream login <upstream>` (with `-c` and the Config's absolute path, unless the Config is at the default location), and an Upstream skipped at startup for that reason is listed in the Gateway's MCP `instructions`, so the Agent can tell you, along with the restart of sprut that the fix needs.

### The `oauth` object

```json
{
  "mcpServers": {
    "corp": {
      "url": "https://mcp.example.com/mcp",
      "oauth": {
        "clientId": "sprut-cli",
        "clientSecret": "${CORP_CLIENT_SECRET}",
        "scopes": ["mcp:read", "mcp:write"]
      }
    }
  }
}
```

| Field | Meaning |
| --- | --- |
| `clientId`, `clientSecret` | A client registered with the authorization server beforehand. Without them, a Login uses sprut's Client ID Metadata Document, or else registers a new client with Dynamic Client Registration (see [OAuth](#oauth)). |
| `scopes` | Exactly the scopes to request. Without it, sprut requests what the server's challenge names, or else every scope it lists as supported. `[]` requests none. |

Changing `url`, `oauth.clientId` or `oauth.scopes` needs a new Login; changing `oauth.clientSecret` does not.

### Where Credentials live

In `$XDG_STATE_HOME/sprut/credentials/<upstream>.json` (`~/.local/state/sprut/credentials/` by default), readable only by you (file `0600`, directories `0700`). Each has a `<upstream>.lock` beside it, which every sprut process takes before renewing, so that several Agents' sprut processes share one Upstream's Credentials without spending a rotating refresh token twice. Tokens, client secrets and authorization codes never appear in logs, even with `-v`, and errors from an authorization server are reported only by their error code and HTTP status.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Clean exit: the Agent closed stdin, SIGINT or SIGTERM, or a successful dry run. |
| 1 | A Config error (`sprut upstream list` on a missing Config is not one), a `sprut upstream add` that would make the Config invalid or whose name is taken, a `sprut upstream remove`, `enable` or `disable` of an Upstream that is not in the Config, an `enable` of an invalid entry, a session with the Agent that fails other than by EOF on stdin (such as a read error), a dry run in which some Upstream failed, a `sprut upstream list --check` in which some enabled Upstream failed or needs a Login, or a `sprut upstream login` or `logout` that failed: a Login that failed, or an Upstream that is not in the Config or not an OAuth Upstream. |
| 2 | A usage error, such as an unknown flag or command, or a `sprut upstream add` flag that doesn't apply to the Upstream's Transport. Bare `sprut` exits 2 too, so it never starts the server by accident. |

## Upgrading from v0.2

v0.3 removes the `sprut auth` command group, with no alias:

| v0.2 | v0.3 |
| --- | --- |
| `sprut auth login <upstream>` | `sprut upstream login <upstream>` |
| `sprut auth login` (no names) | gone: run `sprut upstream login <upstream>` for each Upstream whose `AUTH` in `sprut upstream list` says to |
| `sprut auth logout <upstream>` | `sprut upstream logout <upstream>` |
| `sprut auth status` | the `AUTH` column of `sprut upstream list` |

Stored Credentials carry over unchanged.

## System Overview

The sections from here to [License](#license) are the repository's contract for contributors and coding agents: what the code is made of and what must stay true when it changes. The terms are those of [GLOSSARY.md](GLOSSARY.md).

sprut is one Go module, `github.com/marvell/sprut`, that builds one binary. `main.go` passes the process's arguments, environment and standard streams to `cli.Run` in `internal/cli`, which parses the command line and returns the exit code. `internal/cli` delegates the work: `internal/config` reads and edits the Config, and `internal/gateway` starts the Upstreams, serves their tools to the Agent as one MCP server, and holds OAuth and Code mode. `internal/gateway` in turn uses `internal/credentials` for stored Credentials and `internal/sandbox` to run Scripts. The Audit log of `internal/audit` is created and closed by `internal/cli`, which hands it to `internal/gateway` to write the events.

Each Agent runs its own `sprut serve` process over stdio, and that process starts every Upstream itself: there is no daemon and no shared process ([ADR-0001](docs/adr/0001-stdio-process-per-agent-no-daemon.md)). Upstream tools are exposed only over MCP ([ADR-0002](docs/adr/0002-mcp-server-only-no-shell-interface.md)). Several `sprut` processes share one Upstream's Credentials through locked files ([ADR-0003](docs/adr/0003-credentials-in-locked-files.md)). Code mode runs Scripts in an embedded QuickJS VM ([ADR-0005](docs/adr/0005-code-mode-embedded-quickjs-read-only-tools.md)), and a Script may call every Namespaced tool ([ADR-0006](docs/adr/0006-scripts-call-every-tool.md)).

## Local Interface & Invariants

- `main` (`main.go`): the binary's entry point. It calls `cli.Run(ctx, os.Args, os.Environ(), os.Stdin, os.Stdout, os.Stderr)` and exits with the code that returns.
- Invariant: `ctx` is cancelled by the first SIGINT or SIGTERM (`signal.NotifyContext`). Once it is cancelled, `main` restores the default signal behaviour (`stop`), so a second signal kills a shutdown that hangs.
- Side effects: `main` reads `os.Args` and the process environment, hands over the standard streams, handles SIGINT and SIGTERM, and calls `os.Exit`.

## Subdirectories & System Boundaries

- internal: [./internal/README.md](./internal/README.md) - Every package besides `main`: `cli` (the program as a function), `gateway` (Upstreams, the MCP server, OAuth, Code mode), `config` (the Config file), `credentials` (stored Credentials and their renewal), `sandbox` (Scripts), `audit` (the Audit log), the helpers `statedir`, `atomicfile` and `chars`, and `mcptest` (fake Upstreams for tests).
- pages: [./pages](./pages) - What GitHub Pages serves at `https://marvell.github.io/sprut/`, published by the `pages` job of `.github/workflows/ci.yml` from each push to `main` that passes `check`. It holds `oauth/client-metadata.json`, sprut's Client ID Metadata Document, whose URL there is the client ID that `internal/gateway` sends (`clientMetadataURL`).

## Global Invariants

- Only `main` touches `os.Args`, the process environment, `os.Stdin`, `os.Stdout`, `os.Stderr` and `os.Exit`; every other package takes them as parameters, starting at `cli.Run`. `forbidigo` in `.golangci.yml` enforces it, with exceptions for `main.go`, `internal/mcptest/stdio.go` (the fake stdio Upstream is a process of its own) and `_test.go` files.
- Every test file is in an external `_test` package and reaches its package through the exported API alone ([ADR-0004](docs/adr/0004-black-box-tests-in-any-package.md)). `testpackage` in `.golangci.yml` enforces it; the one exception is the test of package `main`.
- While `sprut serve` serves an Agent, stdout carries only MCP traffic. Logs go to stderr as logfmt (`internal/cli`: `newLogger`), and so do a usage error and the help shown with it (`internal/cli`: `usageError`). Help asked for with `-h` or `--help`, and `--version`, print to stdout and exit without serving.
- A Namespaced tool is named `<upstream>__<tool>` (`internal/gateway`: `separator`). An Upstream's name matches `^[a-z0-9-]+$` (`internal/config`: `validName`), so the separator never appears in it.
- An Upstream that fails or times out at startup is skipped, never fatal: `gateway.Start` returns no error, and `Gateway.SkippedCount` counts the skipped ones.
- A Script calls only Namespaced tools, never `execute` itself (`internal/gateway`: `scriptRun.call`), and reaches its host only through `console` and `call` (`internal/sandbox`: `Run`).
- A Credentials file is written and deleted only under an exclusive flock on its sibling lock file, and replaced through `atomicfile.Write`, never in place (`internal/credentials`: `Store.lock`, `lock.save`).
- `cli.Run` returns 0 for success, 1 for a failure and 2 for a usage error; see [Exit codes](#exit-codes).

## Global Side Effects

- The Config file: read by `config.Open`; written by `config.Edit` through `atomicfile.Write`, a new file with mode 0600 and missing parent directories with 0700.
- The state directory, `$XDG_STATE_HOME/sprut` or `~/.local/state/sprut` (`statedir.Dir`), with its directories set to 0700 (`statedir.MkdirPrivate`): `credentials/<upstream>.json` and `credentials/<upstream>.lock` (`internal/credentials`), and `audit/<agent>/<start time>.jsonl` (`internal/audit`), each file with mode 0600.
- Child processes: each stdio Upstream runs in its own process group, and is stopped with SIGTERM, then SIGKILL (`internal/gateway`: `stdioUpstream`).
- Network: Streamable HTTP connections to HTTP Upstreams, and OAuth requests to their Authorization Servers at Login and at renewal (`internal/gateway`).
- A Login listens on `127.0.0.1` at a port the OS chooses for the OAuth callback, and opens the browser with `open` or `xdg-open` (`internal/gateway`: `Auth.Login`, `openBrowser`).
- Standard streams: in `sprut serve`, MCP with the Agent on stdin and stdout, and logs on stderr. The `sprut upstream` commands print their results to stdout, and notes, warnings and errors to stderr; `upstream login` writes only to stderr.

## System Verification

- Run: `go test ./...`
- `mise run check` runs everything CI checks, one step after another: `fmt-check`, `vet`, `lint`, `test` (`go test -race -count=3 -shuffle=on ./...`) and `release-check`.
- The root `main_test.go` runs `testdata/script/*.txtar` under testscript. Each `sprut` in a script runs `main` as a process of its own: the test binary re-executed as the command `sprut-main`, not a release build.

## License

[MIT](LICENSE)
