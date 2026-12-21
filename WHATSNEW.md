# What's new

Notes for the people who use mani, newest first. The full list of changes is in CHANGELOG.md.

## Unreleased

- **A console in your browser.** Run `mani web` in your agents' folder and it opens in the
  browser, with nothing to install: connect your model providers, chat, and manage your agents
  from one place. On Windows, double-click `mani.exe` and the console opens on its folder.
- **Chat with a model or with an agent.** Replies stream as they are written, images can be
  pasted in, and an agent can join the conversation with its tools. When a tool needs your OK,
  the request appears in the chat: allow it once, for the whole conversation, or deny it.
- **Build agents without writing YAML.** New agent starts from a template and lets you try the
  agent in a real conversation before saving it. The editor keeps the form and the YAML side by
  side, and saving keeps your comments and formatting.
- **See every run.** The Runs page lists what your agents did, whoever started them, with each
  tool call, its result, and the limits it ran with.
- **Schedules and approvals.** Agents with triggers run while the console is open. Pause them,
  run them now, or add a new schedule; when a scheduled run needs your OK, it waits in Approvals
  instead of failing.
- **Hosted MCP servers.** Connect an agent to an MCP server on the web, sign in when it asks,
  and pick which of its tools the agent may use. Keep tokens as Secrets in Settings: they never
  leave your machine.
- **Your own model servers.** LM Studio, vLLM, llama.cpp or a company gateway can be added as a
  provider, next to Ollama, OpenAI, Anthropic, OpenRouter and GitHub Copilot.
- **Long chats keep going.** When a conversation grows too long for the model, older turns are
  summarized instead of failing.
- **Safer commands.** On Linux and macOS, the commands an agent runs are fenced in: they can
  only change files in the agent's workspace, cannot read your home folder and stay offline unless
  you allow it. On Windows they run as before, and mani tells you so.
