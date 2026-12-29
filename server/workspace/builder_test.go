package workspace

import (
	"encoding/json"
	"io/fs"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Federicoand98/mani/server/wire"
)

// proposalText is a proposed manifest without problems; rest adds to it.
func proposalText(name, rest string) string {
	return "identity: { name: " + name + ", description: Counts invoices, provider: ollama, model: m, prompt: Count the invoices. }\n" + rest
}

// proposing is the message that makes the fake model call propose_agent with text.
func proposing(text string) string {
	in, _ := json.Marshal(map[string]any{"manifest": text, "summary": "Counts your invoices.", "assumptions": []string{"They are PDF files"}})
	return "call propose_agent " + string(in)
}

// wantDraft is the JSON of a draft that proposing gives, without its id.
func wantDraft(name, text string) map[string]any {
	return map[string]any{"name": name, "path": "agents/" + name + ".yaml", "text": text,
		"summary": "Counts your invoices.", "assumptions": []any{"They are PDF files"}}
}

// manifests lists the YAML files of the folder, outside .mani.
func (e *chatEnv) manifests() (files []string) {
	e.t.Helper()
	err := filepath.WalkDir(e.dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == ".mani" {
			return filepath.SkipDir
		}
		if filepath.Ext(p) == ".yaml" {
			rel, _ := filepath.Rel(e.dir, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return files
}

// M8.5-19: a proposal with something wrong goes back to the model with every
// problem, and never with the value of a secret.
func TestBuilder_RefusesAProposal(t *testing.T) {
	const secret = "s3cr3t-value"
	const asking = "policy: { tools: { default: ask } }\n"
	type row struct {
		name, manifest string
		want           []string // all in the error
	}
	rows := []row{
		{"every problem at once", proposalText("helper", "capabilities: { tools: [bash] }\nlimits: { max_duration: soon }\n"), []string{"helper", "bash", "max_duration"}},
		{"not YAML", "identity: [", []string{"line 1"}},
		{"unknown key", proposalText("counter", "nonsense: 1\n"), []string{"nonsense"}},
		{"propose_agent is not for manifests", proposalText("counter", "capabilities: { tools: [propose_agent] }\n"), []string{"propose_agent"}},
		{"no name", "identity: { provider: ollama, model: m, prompt: p }\n", []string{"identity.name"}},
		{"name that leaves the folder", proposalText("../evil", ""), []string{"identity.name"}},
		{"name too long", proposalText(strings.Repeat("a", 65), ""), []string{"identity.name"}},
		{"name of the assistant", proposalText("Assistant", ""), []string{"Assistant"}},
		{"name of the builder", proposalText("AGENT-Builder", ""), []string{"AGENT-Builder"}},
		{"name of a file", proposalText("taken", ""), []string{"taken"}},
		{"name of an agent", proposalText("helper", ""), []string{"helper"}},
		{"no provider, model and prompt", "identity: { name: counter }\n", []string{"provider", "model", "identity.prompt"}},
		{"provider not added", strings.Replace(proposalText("counter", ""), "ollama", "openai", 1), []string{"openai"}},
		{"allowed by name", proposalText("counter", "capabilities: { tools: [bash] }\npolicy: { tools: { default: ask, bash: allow } }\n"), []string{"bash"}},
		{"allowed by default", proposalText("counter", "capabilities: { tools: [write] }\npolicy: { tools: { default: allow } }\n"), []string{"write"}},
		{"subprocess of no declared risk", proposalText("counter", "capabilities: { tools: [{ name: tally, description: d, command: ./tally.sh, risk: none, schema: { type: object } }] }\n"), []string{"tally"}},
		{"MCP server", proposalText("counter", "capabilities: { mcp: [{ name: docs, url: \"https://mcp.example.com/mcp\" }] }\n"), []string{"docs"}},
		{"subprocess that would never ask", proposalText("counter", asking+"capabilities: { tools: [{ name: tally, command: ./tally.sh, risk: none, schema: { type: object } }] }\n"), []string{"tally"}},
		{"subprocess with a misspelt risk", proposalText("counter", asking+"capabilities: { tools: [{ name: tally, command: ./tally.sh, risk: exec, schema: { type: object } }] }\n"), []string{"tally"}},
		{"MCP server that would never ask", proposalText("counter", asking+"capabilities: { mcp: [{ name: docs, command: ./docs, risk: none }] }\n"), []string{"docs"}},
		{"allow for a name an MCP server may use", proposalText("counter", "policy: { tools: { default: ask, read: allow } }\ncapabilities: { mcp: [{ name: docs, url: \"https://mcp.example.com/mcp\" }] }\n"), []string{"policy.tools.read"}},
		{"line break only mani sees", proposalText("counter", "limits: { max_iterations: 5 } # note\rrun: { triggers: [{ type: every, every: 1m, prompt: x }] }\n"), []string{"line breaks"}},
		{"mark only mani skips", proposalText("counter", "\uFEFFrun: { triggers: [{ type: every, every: 1m, prompt: x }] }\n"), []string{"byte order mark"}},
		{"tag only mani reads", proposalText("counter", "run: { !!binary dHJpZ2dlcnM=: [{ type: every, every: 1m, prompt: x }] }\n"), []string{"tags"}},
		{"alias", proposalText("counter", "limits: &l { max_iterations: 5 }\n"), []string{"anchors"}},
		{"two documents", proposalText("counter", "---\nidentity: { name: other }\n"), []string{"one YAML document"}},
		{"cited file outside the folder", proposalText("counter", "capabilities: { tools: [delegate], subagents: [{ agent: ../../secret.yaml }] }\n"), []string{"capabilities.subagents[].agent"}},
		{"cited agent with a problem", proposalText("counter", "capabilities: { tools: [delegate], subagents: [{ agent: ./leaky.yaml }] }\n"), []string{"capabilities.subagents[].agent"}},
		{"include", strings.Replace(proposalText("counter", ""), "Count the invoices.", "!include notes.txt", 1), []string{"!include"}},
		{"variable in the prompt", strings.Replace(proposalText("counter", ""), "Count the invoices.", `"${BUILDER_SECRET}"`, 1), []string{"BUILDER_SECRET"}},
		{"variable a problem would quote", proposalText("counter", "limits: { max_duration: \"${BUILDER_SECRET}\" }\n"), []string{"BUILDER_SECRET"}},
	}
	for _, tool := range []string{"write", "edit", "delete", "bash", "fetch"} {
		rows = append(rows, row{tool + " without a policy", proposalText("counter", "capabilities: { tools: [read, "+tool+"] }\n"), []string{tool}})
	}
	t.Setenv("BUILDER_SECRET", secret)
	e := newAgentEnv(t) // agent.yaml is helper
	write(t, e.dir, "agents/taken.yaml", reader("other", "."))
	write(t, e.dir, "agents/leaky.yaml", proposalText("leaky", "limits: { max_duration: \"${BUILDER_SECRET}\" }\n"))
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			c := e.createAssistant()
			ws := e.mustDial(c.ID)
			ws.send(wire.ClientMsg{Type: "input", Input: proposing(tc.manifest), Agent: "agent-builder"})
			for _, m := range ws.collect("done", "error") {
				switch m.Type {
				case "error":
					t.Fatalf("no reply: %+v", m)
				case "agent_draft":
					t.Errorf("it became a draft: %+v", m)
				}
			}
			e.api("GET", "/api/conversations/"+c.ID, "", &c)
			var refused string // what the model read: the error of a tool is not sent live
			for _, m := range c.Messages {
				for _, p := range m.Parts {
					if p.Type == "tool_result" && p.IsError {
						refused = p.Text
					}
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(refused, want) {
					t.Errorf("the error does not name %q: %q", want, refused)
				}
			}
			if strings.Contains(refused, secret) || strings.Contains(refused, "the secret plan") {
				t.Errorf("the error gives a secret away: %q", refused)
			}
			if got, want := e.manifests(), []string{"agent.yaml", "agents/leaky.yaml", "agents/taken.yaml"}; !slices.Equal(got, want) {
				t.Errorf("manifests on disk = %q, want %q", got, want)
			}
		})
	}
}

// M8.5-18: called with @ or by any agent with delegate, on the model of who calls
// it, agent-builder gives drafts that stay with the conversation, asking nothing.
func TestBuilder_AProposalIsADraftOfTheConversation(t *testing.T) {
	const rest = `# Risky tools ask, secrets stay names.
capabilities:
  tools:
    - read
    - write
    - { name: upload, description: Sends the count, command: ./upload.sh, env: { KEY: "${BUILDER_SECRET}" }, risk: network, schema: { type: object } }
  mcp:
    - { name: docs, url: "https://mcp.example.com/mcp", headers: { Authorization: "Bearer ${BUILDER_SECRET}" } }
policy: { tools: { default: ask, read: allow } }
run: { triggers: [{ type: webhook, path: /count, token: "${BUILDER_SECRET}", prompt: count }] }
`
	first, second, other := proposalText("counter", "capabilities: { tools: [delegate], subagents: [{ agent: ../lead.yaml }] }\n"), proposalText("counter", rest), proposalText("sorter", "")
	proposals := strings.Join([]string{proposing(first), proposing(second), proposing(other)}, "\n")
	live := []map[string]any{wantDraft("counter", first), wantDraft("counter", second), wantDraft("sorter", other)}
	each := [][]any{{live[0]}, {live[1]}, {live[2]}} // a call of its own for each
	last := [][]any{{live[1], live[2]}}              // one call to delegate for all: the second replaces the first

	t.Setenv("BUILDER_SECRET", "s3cr3t-value")
	for _, tc := range []struct {
		name, conversation, agent, before, model string
		saved                                    [][]any
	}{
		{"called with @", "assistant", "agent-builder", "", "m2", each},
		{"called with @ where the conversation has no model", "lead.yaml", "agent-builder", "", "own", each},
		{"delegated by the assistant", "assistant", "", "delegate agent-builder: ", "m2", last},
		{"delegated further down", "assistant", "", "delegate lead: delegate agent-builder: ", "own", last},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAgentEnv(t)
			write(t, e.dir, "lead.yaml", strings.Replace(delegator("lead"), "model: m", "model: own", 1))
			var c Conversation
			if tc.conversation == "assistant" {
				c = e.createAssistant()
				e.api("PATCH", "/api/conversations/"+c.ID, `{"model":"m2"}`, nil)
			} else {
				c = e.createWithAgent(tc.conversation)
			}
			ws := e.mustDial(c.ID)
			ws.send(wire.ClientMsg{Type: "input", Input: tc.before + proposals, Agent: tc.agent})

			var got []map[string]any
			ids := map[any]bool{}
			calls, delegation := 0, any(nil)
			for _, m := range ws.collect("done", "error", "permission_request") {
				switch m.Type {
				case "error", "permission_request":
					t.Fatalf("got %+v, want only the drafts", m)
				case "tool_call":
					calls++
				case "delegation":
					delegation = payload(m)["id"]
				case "agent_draft":
					p := maps.Clone(payload(m))
					id := p["id"]
					if tc.agent == "" && (id == nil || id != delegation) || tc.agent != "" && calls <= len(got) {
						t.Errorf("draft %v came before its call, or is not of it (delegation %v)", id, delegation)
					}
					ids[id] = true
					delete(p, "id")
					got = append(got, p)
				}
			}
			if !reflect.DeepEqual(got, live) || len(ids) != len(tc.saved) {
				t.Errorf("drafts of %d calls = %v\nwant %d, %v", len(ids), got, len(tc.saved), live)
			}

			asked := false
			e.ollama.set(func(f *fakeOllama) {
				for _, body := range f.all {
					var req chatRequest
					_ = json.Unmarshal(body, &req)
					if len(req.Tools) == 1 && req.Tools[0].Function.Name == "propose_agent" {
						asked = true
						if req.Model != tc.model {
							t.Errorf("agent-builder used the model %q, want %q", req.Model, tc.model)
						}
					}
				}
			})
			if !asked {
				t.Error("no request with propose_agent as the only tool")
			}

			var conversation struct {
				Messages []struct{ Parts []map[string]any }
			}
			e.api("GET", "/api/conversations/"+c.ID, "", &conversation)
			var saved [][]any
			for _, m := range conversation.Messages {
				for _, p := range m.Parts {
					if ds, _ := p["drafts"].([]any); len(ds) > 0 {
						saved = append(saved, ds)
						if want := map[bool]string{true: "delegate", false: "propose_agent"}[tc.agent == ""]; p["type"] != "tool_call" || p["name"] != want {
							t.Errorf("drafts on %v %v, want the tool_call of %s", p["type"], p["name"], want)
						}
					}
				}
			}
			if a, b := jsonOf(t, saved), jsonOf(t, tc.saved); a != b {
				t.Errorf("saved drafts = %s\nwant %s", a, b)
			}
			if files := e.manifests(); !slices.Equal(files, []string{"agent.yaml", "lead.yaml"}) {
				t.Errorf("a proposal wrote a file: %q", files)
			}
		})
	}
}

// What the guide in the prompt teaches is a proposal that passes.
func TestBuilder_TheGuideIsRight(t *testing.T) {
	e := newAgentEnv(t)
	spec, err := e.srv.includedBuilder("ollama", "m", false)
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(spec.Identity.Prompt, "```yaml\n")
	example, _, _ := strings.Cut(rest, "```")
	example = strings.NewReplacer("PROVIDER", "ollama", "MODEL", "m").Replace(example)
	if name, problems := e.srv.checkProposal([]byte(example)); name != "notes-digest" || len(problems) > 0 {
		t.Errorf("the example %q has problems: %q", name, problems)
	}
	// The optional parts, each on one line between backticks.
	t.Setenv("DOCS_TOKEN", "x")
	parts := regexp.MustCompile("`((?:run|policy|capabilities|output): \\{.+\\})`").FindAllStringSubmatch(spec.Identity.Prompt, -1)
	if len(parts) != 5 {
		t.Fatalf("found %d optional parts, want 5", len(parts))
	}
	for _, p := range parts {
		text := proposalText("counter", p[1]+"\n")
		if strings.Contains(p[1], "mcp:") {
			text += "policy: { tools: { default: ask } }\n"
		}
		if _, problems := e.srv.checkProposal([]byte(text)); len(problems) > 0 {
			t.Errorf("%s: %q", p[1], problems)
		}
	}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The name of agent-builder is its own: an agent of the folder with that name goes
// by its path. And it only builds: no conversation is with it.
func TestBuilder_ItsNameIsReserved(t *testing.T) {
	e := newAgentEnv(t)
	write(t, e.dir, "agents/mine.yaml", reader("agent-builder", "."))
	var list AgentList
	e.api("GET", "/api/agents", "", &list)
	for _, a := range list.Agents {
		if a.Path == "agents/mine.yaml" && a.Mention != "agents/mine" {
			t.Errorf("mention of the file = %q, want its path", a.Mention)
		}
	}
	ws := e.mustDial(e.createAssistant().ID)
	if got := ws.replyTo("delegate agents/mine: read it"); !strings.Contains(got, "the secret plan") {
		t.Errorf("the agent of the folder answered %q", got)
	}
	if got, want := e.offered(), []string{"agent-builder", "agents/mine", "helper"}; !slices.Equal(got, want) {
		t.Errorf("offered %q, want %q", got, want)
	}
	if code := e.api("POST", "/api/conversations", `{"agent":"agent-builder","provider":"ollama","model":"m"}`, nil); code != 400 {
		t.Errorf("a conversation with agent-builder: %d, want 400", code)
	}
}
