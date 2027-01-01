---
title: Let agents call each other
description: "Cite another manifest as a subagent: each agent keeps its own prompt, model and tools, and the strictest permission of the chain applies."
weight: 5
---

Goal: an agent that hands parts of its work to other agents, each with a manifest of its own that
also runs alone.

Prerequisites: a model that can use tools, and one manifest that already works.

## Write the agents to call

An agent that gets called is an ordinary manifest. This one only reads:

{{< repofile path="delegation/reviewer.yaml" lang="yaml" >}}

This one only writes:

{{< repofile path="delegation/scribe.yaml" lang="yaml" >}}

`identity.name` is how the caller's model picks the agent, and `identity.description` is all it
knows about it. Say what the agent does and what it needs to be given.

## Cite them from the caller

{{< repofile path="delegation/lead.yaml" lang="yaml" >}}

The path is relative to the file that cites it. `name` and `description` can be written in the
entry too, and then they win over those in the file. `prompt`, `model` and `tools` cannot: the
file has its own.

One command checks the caller and every file it cites:

```bash
mani validate --config lead.yaml
```

A cited file that is missing, invalid or a flow is an error on the line that cites it.

## Run it

```bash
mani run --config lead.yaml --task "Review the Go files in src and write the result to review.md"
```

The called agent starts with empty memory: it sees its own prompt, with the `AGENTS.md` of its
workspace unless `context.inject` is `false`, and the task. It does not see the conversation, and
only its final answer goes back to the caller.

Its file is read again at every delegation, so an edit counts from the next one. The name and
description shown to the caller's model stay as they were when the caller started.

## Who may do what

One rule: **the strictest permission of the whole chain applies.** Delegating never gets around a
`deny`. When the caller's manifest cites the agent, a tool gets:

| Caller says | Called agent says | Result |
|---|---|---|
| `allow` | `allow` | runs |
| `allow` | `ask` | one request |
| `ask` | `allow` | one request |
| `ask` | `ask` | one request, not two |
| `deny` | anything | denied |
| anything | `deny` | denied |

With three agents in a row it works the same way: any `deny` denies, otherwise any `ask` asks,
once. As always, `ask` stops only a tool with a risk level other than `none`.

- **A policy also covers tools its agent does not have.** `review-lead` has no `write`, but
  `write: deny` in its policy would stop `scribe`. So would `default: deny`, which covers every
  tool the policy does not name, `delegate` included.
- **Citing an agent authorizes it.** The policy of `review-lead` says nothing about `write`, so
  `scribe` writes without a request. Read the policy of a file before you cite it.
- **`rules`, `redact` and `network` of every caller hold as well.** The rule on `.env` above blocks
  `reviewer`, whose manifest never mentions it.
- **`ask` needs someone to answer.** With `mani run`, in a batch or behind `POST /chat`, the
  request is denied, whichever agent of the chain wanted it.

{{< callout type="info" >}}
  A program that embeds mani can offer agents the manifest does not cite, with `app.WithAgents`.
  Those are not authorized in advance: a tool with a risk level other than `none` that the caller
  does not have needs a request.
{{< /callout >}}

## In a chat, every agent of the folder

In a `mani web` chat, trials included, an agent with `delegate` can also call the agents its
manifest does not cite: every valid manifest of the folder. A file you add, rename or fix counts
from your next message; a trial keeps the list it started with.

- **They are not authorized in advance.** A tool with a risk level other than `none` that the caller
  does not have needs a request, even when the called agent's policy says `allow`. A `deny` still
  denies. Cite the agent to authorize it.
- **The caller's own subagents come first.** One with the same name as an agent of the folder wins.
- **Two files with the same `identity.name`:** the first in path order keeps the name, the others are
  offered by path, such as `agents/reviewer`.
- **You can call one yourself.** Start a message with `@` and its name, and that agent answers that
  message only. It sees the conversation and works under its own permissions: nobody delegated to it.
- **Each delegation is a card in the chat**, with the agent, its task, the tools it used, those it was
  denied, its tokens and its answer. It is still there when you open the conversation again.
- **One of them makes agents.** `agent-builder` is included in mani. Ask the assistant for a new agent,
  or write `@agent-builder` and what you need: it proposes a manifest, mani checks it, and the chat
  shows a draft with its tools, permissions and schedule. Every tool with a risk level starts from
  `ask`. Nothing is written until you press **Save**, which never replaces a file; the agent is then in
  `agents/` and answers to its name. That name is taken: a manifest called `agent-builder` goes by its path.
- **Only in a chat.** A run started by a trigger, by `mani run` or by `mani serve` calls only the
  agents its manifest cites. You are not there to answer, so nothing new appears by itself.

## Limits, workspace and depth

- **Limits count for both.** The tokens and tool calls of `reviewer` count against its own limits
  and against those of `review-lead`. Its own start from zero at every delegation; the caller's add
  up over the whole run. `limits.tool_timeout` does not cut a delegation short;
  `limits.max_duration` of either agent does.
- **Each agent keeps its own workspace.** Without `capabilities.workspace` it is the working
  directory, as for any run.
- **No circles.** Two agents may cite each other, but one that is already running in the chain
  cannot be called again.
- **Depth is capped** by `limits.subagent_depth`, 5 by default. The strictest value in the chain
  wins.

A delegation that fails does not stop the caller: its model gets the error as the result of
`delegate` and decides what to do. Going over the caller's own limits does stop the run.

## Read what happened

A delegation is part of the caller's run, so there is one record, in the caller's journal:

```bash
mani runs --config lead.yaml 72ffe3
```

The events of a called agent are indented and carry the `identity.name` of its file, even when the
entry gives it another `name`. In this extract, without the header and the model calls, `reviewer`
tried a file that a rule of its caller denies:

```
18:24:43.8  tool_call      delegate   {"agent":"reviewer","task":"Review main.go"}
18:24:43.8  |- tool_call      [reviewer] read       {"path":".env"}
18:24:43.8  |- guardrail      [reviewer] read       deny  "secrets"
18:24:43.8  |- tool_call      [reviewer] read       {"path":"main.go"}
18:24:43.8  |- tool_result    [reviewer] read       ok  28 bytes
18:24:43.8  tool_result    delegate   ok  25 bytes
```

The `observability.journal` of the called agent is not used while another agent calls it.

## When not to delegate

- The helper is a few lines and only this agent needs it: write it [inside the
  manifest](../../reference/manifest/#subagents), with `prompt` and `tools`.
- The order of the steps is known in advance: a [flow](../flows/) runs them without asking a model
  what comes next, and can resume.
- The same task over a long list: use a [batch](../batch/).

## What you should see

- `mani validate --config lead.yaml` passes, and fails if you break `reviewer.yaml`.
- One run in `./runs`, with indented events for `reviewer` and `scribe`.
- `review.md`, written by an agent whose caller has no `write`.

Next: [add a tool in any language](../custom-tools/), or [governance](../../concepts/governance/)
for the policy blocks themselves.
