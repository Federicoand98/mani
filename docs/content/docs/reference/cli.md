---
title: CLI
description: Every mani command and flag, with exit codes and the rules about stdout and stderr.
weight: 1
---

```
mani                      interactive terminal chat
mani run --config         one task, the trigger daemon, or a flow
mani batch --config       one agent over a JSONL file of tasks
mani serve --config       expose the agent over HTTP and WebSocket
mani mcp --config         expose the agent to MCP clients over stdio
mani web                  open the browser console on ~/mani, or on a folder
mani init                 scaffold a commented agent.yaml
mani validate --config    check a manifest or a flow without running it
mani runs --config        list past runs, or replay one as a timeline
mani tui                  the chat, named explicitly
mani --help  --version
```

## stdout is a format

Every command keeps the two channels separate. Results go to stdout, everything else to stderr:
progress, warnings, the summary of a batch, logs. A run can be piped into `jq` without filtering
anything out, and `mani mcp` can speak JSON-RPC on stdout without a stray log line breaking the
client.

Logs are quiet by default for `run`, `batch` and `web`, go to stderr for `serve` and `mcp`, and go to
`~/.config/mani/mani.log` for the chat. `--verbose` moves them to stderr.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | success |
| `1` | the run failed, or a task in a batch or flow failed |
| `2` | you invoked it wrong: bad flag, missing or invalid manifest, malformed input |

A failed task in a batch of a thousand still exits `1`, so a wrapper script notices. The records
that succeeded are written, and the next run retries only the failures.

## `mani run`

Runs an agent manifest or a flow file. Which one it is comes from the file: a file whose top-level
key is `flow:` is a flow.

| Flag | Default | Meaning |
|---|---|---|
| `--config PATH` | required | the manifest or flow file |
| `--task TEXT` | | one task, headless; without it the manifest's triggers start |
| `--image PATH` | | attach an image to the task, repeatable |
| `--provenance` | `false` | wrap the result with the run that produced it |
| `--insecure` | `false` | start webhook triggers without authentication, for local development |
| `--in PATH` | | flows only: the records for the flow's `input`, or `-` for stdin |
| `--out DIR` | | flows only: keep every step's records here, which makes the flow resumable |
| `--limit N` | `0` | flows only: at most N new agent runs per step |
| `--set name=value` | | flows only: a parameter's value, repeatable |
| `--verbose`, `--debug` | `false` | logs to stderr |

Without `--task` and without triggers in the manifest, the command refuses rather than doing
nothing. Flow flags on an agent, or `--task` on a flow, are usage errors that name the flag.

```bash
mani run --config agent.yaml --task "Summarize today's log"
mani run --config agent.yaml --task "what broke here?" --image screenshot.png
mani run --config classify.yaml --task "$(cat review.txt)" --provenance
mani run --config agent.yaml                      # trigger daemon, stays in the foreground
mani run --config letters.flow.yaml --out runs/ --set busta=12   # a pipeline
```

Permission requests are denied automatically in headless mode. Nobody is there to answer, and a
run that hangs waiting for a human is worse than one that stops.

The trigger daemon takes a lock in `.mani/locks/` next to the manifest, and one on a durable
queue (`run.scheduler.path`): a second mani process on the same agent, or on the same queue,
exits with the first one's PID. If the daemon loses its lock (the file is removed, or taken over
after a long suspend), it stops and `mani run` exits `1`.

## `mani batch`

One agent over a JSONL file: one line in, one record out.

| Flag | Default | Meaning |
|---|---|---|
| `--config PATH` | required | the manifest |
| `--in PATH` | required | the tasks, one JSON object per line; `-` reads stdin |
| `--out DIR` | | one `<id>.json` per task, which makes the batch resumable |
| `--jobs N` | `1` | tasks at a time |
| `--limit N` | `0` | stop after N new tasks |
| `--verbose` | `false` | logs to stderr |

```bash
mani batch --config classify.yaml --in reviews.jsonl --out out/ --jobs 4
mani batch --config classify.yaml --in - < reviews.jsonl | jq -c '.result'
```

Each line needs an `id` that is unique and usable as a file name. Any other field you add travels
through to the result untouched. Without `--out` the records stream to stdout as they finish; with
it they become files, and rerunning skips what is already there.

## `mani serve`

| Flag | Default | Meaning |
|---|---|---|
| `--config PATH` | required | the manifest |
| `--addr HOST:PORT` | `:9000` | listen address |
| `--token TOKEN` | | bearer token; falls back to `MANI_SERVER_TOKEN` |
| `--insecure` | `false` | run without authentication, for local development |

Without a token and without `--insecure` the command refuses to start. Every route sits behind
bearer auth, including the WebSocket.

```bash
export MANI_SERVER_TOKEN=secret
mani serve --config agent.yaml --addr :9000
```

## `mani mcp`

Serves the manifest to any MCP client over stdio. The whole agent is one tool: `identity.name` is
its name and `identity.description` is what the calling model reads.

```bash
mani mcp --config reviewer.yaml
claude mcp add reviewer -- mani mcp --config /absolute/path/to/reviewer.yaml
```

Under `mani mcp` the name is required and must match `^[a-zA-Z0-9_-]{1,64}$`, which is stricter
than MCP itself: clients pass tool names to model APIs that refuse anything else.

## `mani web`

Opens the console in the browser for the agents of a folder.

| Flag | Default | Meaning |
|---|---|---|
| `--dir PATH` | `~/mani` | the folder the console manages |
| `--addr HOST:PORT` | `127.0.0.1:7878` | listen address; loopback only, unless `--public-url` is set |
| `--public-url URL` | | the `https` address of a proxy in front of mani, to use the console [from another device](#from-another-device) |
| `--no-open` | `false` | print the link without opening a browser |
| `--verbose` | `false` | logs to stderr |

```bash
mani web                  # Home: ~/mani, from wherever you start it
mani web --dir .          # the current folder
mani web --dir ~/agents --addr 127.0.0.1:8080 --no-open
```

Without `--dir` the console opens **Home**, `~/mani`, and creates it with `agents/` the first time. New
agents go in `agents/` of the active folder; the ones in other subfolders keep working. If the folder
you start from already has agents or conversations, the console says so and offers to open it, until
you dismiss the notice. Nothing is moved.

The button with the folder's name, at the top of the page, changes the active folder: Home, a recent
one, or **Open folder**. One folder is active at a time. Leaving it stops its scheduled agents and the
reply being written, after a dialog that says how many; the schedules start again when you come back.
The recent folders are kept in `~/mani/.mani/folders.json`, and the next `mani web` opens Home again.

Without `--public-url`, an `--addr` that is not this machine (`127.0.0.1`, `localhost`, `::1`) is a
usage error: the console drives agents that can run commands.

Each start prints a link with a one-time token. The first browser to open it gets a session
cookie, the token is replaced, and mani prints a fresh link for another browser. Without the
cookie, every `/api` request answers `401`.

A busy port is reported with the port in the message; pass another `--addr`.

Conversations started in the console are saved in `<dir>/.mani/sessions`, one JSON file each.
The first one creates `<dir>/.mani/.gitignore`, so they stay out of git without touching the
project's own ignore file. A reply in progress keeps running when the browser tab closes, and
stopping `mani web` stops it and saves what was written.

### From another device

Put a proxy that speaks HTTPS in front of mani, and tell mani the address people type:

```bash
mani web --public-url https://mani.example.com --no-open
```

```text
# Caddyfile, on the same machine
mani.example.com {
	reverse_proxy 127.0.0.1:7878
}
```

- mani answers only to that name, pages and WebSockets alike. Every other one gets a `403`, and that
  includes `127.0.0.1` on the machine itself.
- The session cookie is sent over HTTPS only. mani does not speak HTTPS: the proxy does.
- The proxy must pass on the `Host` it receives, and WebSockets. Caddy does both on its own; nginx needs
  `proxy_set_header Host $http_host;`, `proxy_http_version 1.1;`, the `Upgrade` and `Connection` headers, and
  `proxy_read_timeout 1h;`, or it closes a chat that is silent for a minute.
- The URL is `https://`, one name and an optional port. mani answers at its root, not under a path.
- The one-time link works as usual, and points at the public address. Whoever opens it first is signed in,
  and can do what you can: run agents and commands on that machine.
- Leave `--addr` on `127.0.0.1` when the proxy is on the same machine. With the proxy elsewhere, pass for
  example `--addr 0.0.0.0:7878`, and let only the proxy reach that port: between the two there is no
  encryption.
- **Browse** is off, because its dialog would open on the computer running mani. Type the folder's path.
- Hosted MCP servers send you back to `https://mani.example.com/oauth/callback` after the sign-in. If you
  registered the client yourself, add that address to it.

### Who answers in the chat

A new conversation has the **assistant**, an agent included in mani. It reads and searches the
folder on its own, asks before writing, deleting, running a command or going online, and
[delegates](../../guides/delegation/#in-a-chat-every-agent-of-the-folder) to the agents of the
folder. It uses the model picked in the chat. The button next to the model changes who answers: the
assistant, an agent of the folder, or **Model only**, without tools, for the models that cannot use them.

**Customize the assistant** writes its manifest to `agents/assistant.yaml` and opens it. While that
file is valid it answers instead of the included assistant; delete it to go back.

Start a message with `@` to send only that one to an agent of the folder.

### Creating an agent

In the chat, ask the assistant for an agent or write `@agent-builder` and what you need: you get a
[draft to check and save](../../guides/delegation/#in-a-chat-every-agent-of-the-folder). To set it up by
hand, use the workbench.

Choose a template under **Agents - New agent**, or import an existing YAML file. The workbench
keeps configuration beside a real trial chat; drag the divider, or focus it and use the arrow
keys, to resize them. Small screens switch between Configure and Try agent.

Instructions support Markdown source and preview, preserving newlines and indentation in the
manifest. Tools selects the available capabilities; Policy sets Allow, Ask or Deny. Output,
Limits, Run, Records and File are under **Advanced options**. Drafts survive a page reload.
Edits patch only the YAML values involved, preserving template comments and untouched includes.
The YAML tab is editable and follows the fields; a problem in the list leads to its field, or to
its line when the YAML does not parse.

Opening a saved agent from **Agents** uses the same workbench, without File (rename from the
list). **Save** or Ctrl+S writes it; if the file changed on disk meanwhile, you choose to reload
or overwrite, and leaving with unsaved changes asks first.

**Start trial** builds an ephemeral agent from the current settings. Its tools execute for
real, with approvals in the conversation, but its history and journal are not saved. After
editing settings, **Apply changes** explicitly starts a fresh trial; it is unavailable while
the current turn is active. Stop or finish that turn first.

**Tools - MCP** lists the agent's MCP servers. Each is Local (`command`) or Remote (`url`), with
its risk level and, for a remote one, its headers. A `${NAME}` in a header value shows whether the
environment covers it, or offers **Set secret**, which stores the value in `auth.json` and never
writes it into the manifest. **Test connection** shows the transport and the server's tools; the
checkboxes write `tools:`, and ticking them all removes the key. A server that wants OAuth shows
**Connect**: the sign-in page opens in another tab, the redirect comes back to the console, and the
token is saved for every agent that uses that `url`. A server without dynamic registration asks
for a Client ID (and secret) first.

**Settings - Secrets** lists the names of the Secrets in `auth.json`, marks those the environment
covers, and adds, replaces or removes them. A value never comes back to the browser.

**Workspace folder - Browse** opens the operating system's native directory selector on the
machine running mani. It can select outside `--dir`, subject to OS permissions; file tools are
then confined to the selected workspace. The separate manifest destination under File remains
inside `--dir`. Linux needs a desktop session and `zenity` or `kdialog`; macOS uses its native
AppleScript chooser and Windows uses PowerShell's native folder dialog. When native selection
is unavailable, the console reports the error and the path can still be entered manually.

### Triggers and approvals

While `mani web` is running, every agent of the folder with `run.triggers` starts by itself, as
with `mani run`. There is no `--insecure`: a webhook trigger needs its `token` or
`MANI_WEBHOOK_TOKEN`, or its agent shows an error. Each agent takes the same lock as `mani run` (`.mani/locks/` next to the
manifest): if another mani process already runs its triggers, **Schedules** shows the agent as
locked with that process's PID, and does not start a second daemon. Saving the manifest, or the
provider settings, replaces the daemon after the task in flight finishes.

**Schedules** is one table with a row per trigger, grouped by agent: when it starts and its task,
the next and last start, and the agent's last run. **Pause** stops an agent's triggers without
touching the manifest; the choice is saved in `<dir>/.mani/schedules.json` and survives a
restart. **Run now** queues one task with source `manual`. A webhook that cannot listen on its
`addr` shows the error in place of its next start. **New schedule** adds an interval, daily or
webhook trigger to an agent, and the bin on a row removes it: both change only that entry of
`run.triggers`, and a file changed meanwhile is an error, never an overwrite. With a durable
queue, failed tasks show as "N failed" on the agent; the queue itself is set in the agent's Run
section.

A triggered run that hits an `ask` does not fail: it waits in **Approvals** until you choose
**Allow** or **Deny**, for that call only, or until `run.approval_timeout` passes (default `1h`),
when it is denied as expired. To allow a tool for good, change the policy (**Edit policy**). A
count of waiting requests shows on Approvals in the sidebar and in the tab title. Waiting requests
are kept in `<dir>/.mani/approvals/`: if `mani web` stops, they expire when that agent's triggers start
again in `mani web`, and their task fails instead of running again, so no tool call is repeated. **Home** shows what is waiting
for you, an agent that needs sign-in to an MCP server included, and the next starts.

## `mani init`

| Flag | Default | Meaning |
|---|---|---|
| `--template NAME` | `agent` | which template to scaffold |
| `-o PATH` | `agent.yaml` | output file |
| `--force` | `false` | overwrite the output file if it exists |

Every template is commented block by block, and the blocks it does not use are there as
commented examples. `mani web` offers the same templates when you create an agent.

| Template | What you get |
|---|---|
| `agent` | Reads and writes files in its folder; writing asks first. |
| `docs` | Reads and searches the documents of its folder and answers with sources. |
| `monitor` | Runs read-only checks every morning; rules forbid deleting and `sudo`. |
| `classifier` | One text in, one checked JSON answer out. No tools. |
| `blank` | Only a name and a model; every other block is a commented example. |

## `mani validate`

Loads a manifest or a flow and reports what it found, without calling a model.

```bash
mani validate --config agent.yaml
```

```
agent.yaml: ok
  identity:     my-agent (ollama / qwen3.5:9b)
  tools:        2
  subagents:    0
  triggers:     0
  output:       structured
```

It resolves included files and `${VAR}` references, checks tool names, policy rules and journal
settings, and on a flow it also loads every manifest the flow names and checks each `where` against
the schema of the agent it reads. `--set name=value` fills a flow's parameters; without it, a
required parameter is listed as not set rather than failing the command. Warnings, such as an enum
with more than 200 values, go to stderr and do not fail the command.

## `mani runs`

| Flag | Default | Meaning |
|---|---|---|
| `--config PATH` | | read the journal location from this manifest |
| `--path PATH` | | a JSONL directory or a SQLite file, overriding the manifest |
| `--limit N` | `20` | how many runs to list |
| `--status STATE` | | filter by `ok`, `error` or `cancelled` |
| `--since DUR` | | only runs newer than this, for example `24h` |
| `--json` | `false` | JSON instead of the table |

With an id as a positional argument it prints that single run as a timeline. A unique prefix is
enough:

```bash
mani runs --config agent.yaml --status error --since 24h
mani runs --config agent.yaml 82fdb6
mani runs --path ./runs.db --json | jq '.[].summary.blocked'
```

Next: [the manifest](../manifest/).
