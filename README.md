

# mani

**A Declarative Agent Runtime in Go.** Define governable AI agents as configuration, run them
headless, as a service, or on triggers — with policy, limits and an audit trail built in.

> Learning project (`github.com/Federicoand98/mani`): every piece exists for a reason. Minimal,
> hexagonal, `core/` has zero external dependencies — readable end to end.

**Documentation: [federicoand98.github.io/mani](https://federicoand98.github.io/mani/)** —
install, first agent, CLI and manifest reference.

## Why mani

The thesis is **agents as configuration, not code**.

- **Declarative / manifest-first** — an agent (model, tools, policy, limits, triggers, MCP
  servers, subagents, output schema) is one YAML file, not glue code: eight blocks, one question
  each.
- **Governance-first** — per-tool policy, risk levels, pattern rules and per-run limits live in
  the runtime, so a manifest-defined agent can run **unattended** safely by construction — and
  the **run journal** records what it actually did.
- **Minimal & legible** — hexagonal architecture, no framework sprawl, a single Go binary.

The classic coding-agent tools (`read`, `edit`, `write`, `bash`) are **batteries included and the
canonical example, not the identity** — a coding agent is just one manifest.

## See it

The manifest declares the shape of the answer, the runtime validates it, and the run drops into
a unix pipeline like any other command:

![An agent returning typed JSON, piped into jq](_examples/demo/triage.gif)

Two more on the [demos page](https://federicoand98.github.io/mani/docs/demos/), with the tapes
they were recorded from in [`_examples/demo/`](_examples/demo/):

- [`unattended.gif`](_examples/demo/unattended.gif) — no `--task`: the agent starts itself on a
  trigger, gets `SIGKILL`ed mid-work, and **resumes the same task** on restart. The journal shows
  the policy blocking `rm -rf` on every pass, while nobody was watching.
- [`polyglot.gif`](_examples/demo/polyglot.gif) — eight lines of Python become a governed tool:
  JSON in on stdin, JSON out on stdout, no plugin SDK and no Go.

## Install

Needs Go 1.25+ (see `go.mod`). For the default provider, a local [Ollama](https://ollama.com).

```bash
go install github.com/Federicoand98/mani/cmd/mani@latest

mani init                             # scaffold a commented agent.yaml
mani validate --config agent.yaml     # check it without running anything
mani run --config agent.yaml --task "hello"
mani                                  # or just start the interactive chat
mani web                              # or the console in the browser, on ~/mani (release builds)
```

Config lives in `~/.config/mani/config.json`; credentials never touch a manifest — they go in
`$XDG_DATA_HOME/mani/auth.json` (default `~/.local/share/mani/auth.json`, mode 0600), managed
with `/login` in the TUI.

## In the browser

`mani web` opens a console on the agents of a folder, served by the binary itself on
`127.0.0.1:7878`. The folder is `~/mani` unless you pass `--dir`, and you can change it from the page.

- **Chat** with the included assistant, which reads the folder on its own, asks before anything
  riskier and delegates to your agents; or with one agent, or with a model alone.
- **Create agents** by asking for one in the chat, or in a workbench that keeps the form, the YAML and
  a real trial side by side.
- **Operate them**: scheduled agents run while the console is open, an `ask` waits in Approvals, and
  every run that kept a journal is on the Runs page.

The console ships in release builds and with `make build`; a plain `go install` leaves it out and says
so. Reference: [`mani web`](https://federicoand98.github.io/mani/docs/reference/cli/#mani-web).

## Inside your editor

`mani mcp --config agent.yaml` serves a manifest as an MCP server over stdio, so Claude Desktop,
Claude Code, an IDE or another agent can call it. The whole agent is **one tool**: its name is
`identity.name` and its description is what the calling model reads.

```bash
claude mcp add reviewer -- mani mcp --config /absolute/path/to/reviewer.yaml
```

Policy, limits and the journal still apply, because they live in the runtime and not in the
transport — an agent called from inside an editor leaves the same audit trail as one started by a
trigger. Guide: [use it from your editor](https://federicoand98.github.io/mani/docs/guides/editor-mcp/).

## More than one agent

A file that declares `flow:` wires manifests into a pipeline, and the same `mani run` executes it:

```yaml
flow: idea_letters
about: "Rebuilds the timeline of a busta from its transcribed letters"

steps:
  - step: fetch_letters
    does: "Downloads the transcribed letters of the busta"
    run: python fetch.py --busta ${BUSTA}

  - step: extract_facts
    does: "Reads one letter and extracts sender, recipient, place and date"
    agent: extract.yaml
    for_each: fetch_letters      # one run per record, four at a time
    jobs: 4

  - step: build_timeline
    does: "Resolves people and places and orders the letters in time"
    run: python merge.py
    from_all: extract_facts      # one run, over every record

result: build_timeline
limits: { tokens: 2000000 }      # a ceiling for the whole pipeline
```

Steps run in the order written and may only read the steps above them, so the graph is acyclic by
construction. Resuming follows make's rule: a record newer than what it was made from is not made
again, so rerunning a finished pipeline calls no model and one more input costs one more run. One
agent over a file of tasks is the same machinery with one step, and gets a shortcut:

```bash
mani batch --config classify.yaml --in reviews.jsonl --out out/ --jobs 4
```

A flow can take parameters (`${params.busta}`, filled with `--set busta=12`), filter a step's input
(`where: { confidence: low }`) and join branches (`from_all: [letters, people]`). It is
deliberately not LangGraph: no shared mutable state, no cycles, no expressions — a `where` tests a
value an agent declared, so the judgement stays with the agent. Guides:
[build a pipeline](https://federicoand98.github.io/mani/docs/guides/flows/) ·
[process a file of tasks](https://federicoand98.github.io/mani/docs/guides/batch/).

## One block, one question

A manifest has eight top-level blocks, and each answers exactly one question. That is the whole
mental model, and it tells you where anything new belongs.

| Block | Question | |
|---|---|---|
| `identity` | who thinks? | provider, model, prompt |
| `capabilities` | what can it do? | tools, MCP, subagents, workspace |
| `context` | what does it see and remember? | window, compaction, injection |
| `output` | what does it return? | response schema |
| `policy` | what is it allowed to do? | per-tool permissions, rules, redaction, network |
| `limits` | how much may it consume? | tokens, calls, duration, timeouts |
| `run` | when does it start, and how? | triggers, scheduler |
| `observability` | what does it leave behind? | tracing, journal |

Unknown keys are a **hard error**, never a silent no-op. Every key, with defaults, is in the
[manifest reference](https://federicoand98.github.io/mani/docs/reference/manifest/).

## Documentation

Everything is on the site: [federicoand98.github.io/mani](https://federicoand98.github.io/mani/).

- [Getting started](https://federicoand98.github.io/mani/docs/getting-started/) — install, then an
  agent that returns typed JSON
- [CLI reference](https://federicoand98.github.io/mani/docs/reference/cli/) — every command and flag
- [Manifest reference](https://federicoand98.github.io/mani/docs/reference/manifest/) — every block
  and key
- [`_examples/`](_examples/) — runnable manifests, flows and demos
- [CONTRIBUTING.md](CONTRIBUTING.md) — scope filter, invariants, how to send a change
- [CHANGELOG.md](CHANGELOG.md) — what changed, release by release

## Status

| Area | State |
|---|---|
| Declarative manifest (8 blocks) + headless `run` | ✅ |
| CLI: `init`, `validate`, `run`, `batch`, `runs`, `serve`, `mcp`, `web`, `tui`, `--version` | ✅ |
| Providers: Ollama, OpenAI, Anthropic, GitHub Copilot, OpenRouter | ✅ |
| Tools: `read` `write` `edit` `delete` `glob` `grep` `bash` `fetch` `planning` `delegate` | ✅ |
| MCP client, subprocess tools in any language | ✅ |
| MCP **server** mode: the agent as one tool, over stdio | ✅ |
| Policy: allow/ask/deny, risk levels incl. `network`, rules, redaction, per-run limits | ✅ |
| Triggers (every / daily / webhook) + durable queue that survives crashes | ✅ |
| Structured output (typed response schema) | ✅ |
| Run journal / audit trail (`mani runs`, `GET /runs`), JSONL or SQLite | ✅ |
| Agent server (REST + WebSocket, bearer auth) | ✅ |
| Sessions, planning, subagents, hooks, tracing, compaction, image input | ✅ |
| Delegation: an agent calls another manifest, under the strictest permission of the chain | ✅ |
| Browser console (`mani web`): assistant, workbench, runs, schedules, approvals | ✅ |
| Flows: a pipeline of manifests, resumable, with a budget for the whole run | ✅ |
| `mani batch`: one agent over a JSONL file, resumable, with `--jobs` | ✅ |
| Provenance on results (`--provenance`) + the result in the journal | ✅ |
| Vocabularies from a file (`enum: !include`) + deep schema validation | ✅ |
| Asynchronous human approval | ✅ in `mani web`, 🚧 elsewhere |
| Notification channels | 🚧 next |
| Python SDK · container images | 🗺️ roadmap |

## Architecture

Hexagonal (Ports & Adapters). The single invariant: **`core/` has zero external dependencies.**
Dependency arrows always point inward.

```
cmd/mani/            composition root — TUI, run, batch, serve, mcp, init, validate, runs,
                     and the flow executor (one engine: a batch is a flow of one step)
app/                 application service — Runtime, events, builder, governance, triggers,
                     subagents
manifest/            the declarative grammar — manifest and flow spec, loading, validation
journal/             Journal port + in-memory, JSONL and multi adapters
journal/sqlite/      SQLite adapter (the only package that links the driver)
journal/journaltest/ the contract every journal adapter runs
internal/scheduler/  durable task queue
server/              driving adapter — REST + WebSocket
server/mcpserver/    driving adapter — MCP server over stdio (the agent as one tool)
tui/                 driving adapter — terminal UI (BubbleTea)
core/                domain — Agent, Memory, LLMClient port, hooks, types
llm/*/               driven adapters — ollama, openai, anthropic, copilot, openrouter
tool/                Tool interface + registry
tool/fs/             read/write/edit/delete/glob/grep      tool/bash/   shell
tool/fetch/          HTTP GET with SSRF guard              tool/mcp/    MCP client
tool/subprocess/     external-process tools
config/              config + credentials on disk          session/     session storage
```

Interfaces are defined in the **consuming** package (Go idiom): `LLMClient`, `Memory`,
`PreToolUseHook` live in `core/`; `Tool` lives in `tool/`.

Governance and observability are **pure composition over hooks** — policy rules, limits and the
journal add zero lines to `core/`. The journal writes append-only JSONL (one file per run) behind
a `Journal` port; a SQLite adapter is a drop-in alternative behind one manifest key, and
`journal/journaltest` is the contract both of them — and any third one — must pass.

```bash
go build ./... && go test ./...
```

## Roadmap

1. **Asynchronous human approval outside the console** — under `mani web`, an unattended agent
   already pauses on a sensitive action and waits for an ok. `mani run` still has to choose `allow`
   or `deny` up front, and nothing notifies you that an agent is waiting.
2. **Python SDK** — drive the runtime over the agent server.

Feature filter: does it deepen manifest expressiveness, safe autonomy, or operability as a
service? If not, it's out of scope.

## Stability

**This is a learning project.** It works, it's tested, and it's honest about what it isn't: the
public API is **unstable until 1.0** — packages, manifest keys and tool names may change between
minor versions. Pin a version if you depend on it.

## License

[Apache License 2.0](LICENSE).
