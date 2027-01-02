# What's new

Notes for the people who use mani, newest first. The full list of changes is in CHANGELOG.md.

## Unreleased

## 0.4.0

- **Use the console from another device.** If you have your own domain, start mani with
  `--public-url` and its address, and open the console from your phone or another computer over a
  secure connection. mani answers only at that address. Without the option, it stays on this
  computer, as before.

## 0.3.0

- **A console in your browser.** Run `mani web`, or double-click `mani.exe` on Windows, and it
  opens in the browser with nothing to install: connect your model providers, chat, and manage
  your agents from one place.
- **An assistant from the first message.** Write what you need: the assistant reads the files in
  your folder, and asks before it changes a file, runs a command or goes online. Allow it once,
  for the whole conversation, or say no. If you prefer to talk to a model alone, pick Model only.
- **Your agents work together.** The assistant hands work to your agents when they fit it better,
  and a card in the chat shows what each one did. Start a message with `@` and a name to ask an
  agent yourself. Handing work over never gets around something you have denied.
- **Create an agent by asking for it.** Say what it should do. You get a draft that shows its
  tools, its permissions and its schedule, and nothing is saved until you press Save.
- **A home for your agents.** They live in the `mani` folder of your home directory, wherever you
  start mani from. To work on another folder, click the folder name at the top of the page. The
  schedules of the folder you leave stop until you come back.
- **Build agents without writing YAML.** New agent starts from a template and lets you try the
  agent in a real conversation before saving it. The editor keeps the form and the YAML side by
  side, and saving keeps your comments and formatting.
- **See every run.** The Runs page lists what your agents did, whoever started them, with each
  tool call, its result, and the limits it ran with.
- **Schedules and approvals.** Agents with triggers run while the console is open. Pause them,
  run them now, or add a new schedule; when a scheduled run needs your OK, it waits in Approvals
  instead of failing.
- **Agents that remember.** Turn on Notes and an agent keeps its own notes from one run to the
  next, even after you restart mani: a nightly check can tell you only what is new. In the agent's
  Notes tab you read what it remembers, correct it or delete it.
- **Hosted MCP servers.** Connect an agent to an MCP server on the web, sign in when it asks,
  and pick which of its tools the agent may use. Keep tokens as Secrets in Settings: they never
  leave your machine.
- **Your own model servers.** LM Studio, vLLM, llama.cpp or a company gateway can be added as a
  provider, next to Ollama, OpenAI, Anthropic, OpenRouter and GitHub Copilot.
- **Long chats keep going.** When a conversation grows too long for the model, older turns are
  summarized instead of failing.
