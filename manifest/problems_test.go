package manifest

import (
	"strings"
	"testing"
	"time"
)

const threeProblems = `identity:
  name: demo
  provider: ollama
  model: qwen3.5:9b
capabilities:
  tools:
    - name: read
    - name: teleport
policy:
  rules:
    - { tool: bash, pattern: "rm\\s+-rf", action: deny }
    - { tool: bash, pattern: "(unclosed", action: deny }
limits:
  max_duration: 2 minutes
`

func TestCheck_ReportsEveryProblemWithItsLine(t *testing.T) {
	_, ps := Check([]byte(threeProblems), t.TempDir())
	want := []struct {
		path string
		line int
		text string
	}{
		{"capabilities.tools[1]", 8, `tool unknown "teleport"`},
		{"policy.rules[1].pattern", 12, "invalid regex"},
		{"limits.max_duration", 14, "limits.max_duration"},
	}
	if len(ps) != len(want) {
		t.Fatalf("got %d problems, want %d: %+v", len(ps), len(want), ps)
	}
	for i, w := range want {
		if ps[i].Path != w.path || ps[i].Line != w.line || !strings.Contains(ps[i].Message, w.text) {
			t.Errorf("problem %d = %+v, want %s at line %d containing %q", i, ps[i], w.path, w.line, w.text)
		}
	}
}

// Validate keeps its old contract: the first problem, with the old wording.
func TestValidate_IsTheFirstProblem(t *testing.T) {
	spec, ps := Check([]byte(threeProblems), t.TempDir())
	err := spec.Validate()
	if err == nil || err.Error() != "[manifest]: "+ps[0].Message {
		t.Errorf("Validate = %v, want the first problem %q", err, ps[0].Message)
	}
}

func TestCheck_UnknownFieldsAllAtOnce(t *testing.T) {
	src := "context:\n  windw: 10\nlimits:\n  max_tokns: 10\n"
	_, ps := Check([]byte(src), t.TempDir())
	if len(ps) != 2 {
		t.Fatalf("got %+v, want two problems", ps)
	}
	if ps[0].Line != 2 || !strings.Contains(ps[0].Message, "windw") || ps[1].Line != 4 || !strings.Contains(ps[1].Message, "max_tokns") {
		t.Errorf("problems = %+v", ps)
	}
}

// identity has its own decoder, which stops at its first unknown field: one
// problem, still with its line.
func TestCheck_UnknownFieldInIdentity(t *testing.T) {
	_, ps := Check([]byte("identity:\n  name: demo\n  colour: red\n"), t.TempDir())
	if len(ps) != 1 || ps[0].Line != 3 || !strings.Contains(ps[0].Message, "colour") {
		t.Errorf("problems = %+v", ps)
	}
}

func TestCheck_SyntaxError(t *testing.T) {
	_, ps := Check([]byte("identity:\n  name: [unclosed\n"), t.TempDir())
	if len(ps) != 1 || ps[0].Line == 0 {
		t.Errorf("syntax error: %+v", ps)
	}
}

func TestCheck_AGoodManifestHasNoProblems(t *testing.T) {
	src := "identity:\n  name: demo\n  provider: ollama\n  model: m\ncapabilities:\n  tools: [read]\n"
	spec, ps := Check([]byte(src), t.TempDir())
	if len(ps) != 0 || spec.Identity.Name != "demo" {
		t.Errorf("problems = %+v, name = %q", ps, spec.Identity.Name)
	}
}

func TestLineAt_FallsBackToTheEnclosingField(t *testing.T) {
	_, written, err := parse([]byte("policy:\n  rules: []\n"), t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := lineAt(written, "policy.rules[3].pattern"); got != 2 {
		t.Errorf("line of a missing rule = %d, want 2 (the rules key)", got)
	}
}

// run.approval_timeout (M6-4): a positive duration, 1h when absent.
func TestCheck_ApprovalTimeout(t *testing.T) {
	head := "identity:\n  name: demo\n  provider: ollama\n  model: m\nrun:\n"
	for _, c := range []struct {
		value string
		want  time.Duration
		bad   string
	}{
		{"", time.Hour, ""},
		{"  approval_timeout: 30s\n", 30 * time.Second, ""},
		{"  approval_timeout: an hour\n", 0, "run.approval_timeout"},
		{"  approval_timeout: 0s\n", 0, "must be greater than 0"},
		{"  approval_timeout: -5m\n", 0, "must be greater than 0"},
		{"  approval_timout: 30s\n", 0, "approval_timout"},
	} {
		spec, ps := Check([]byte(head+c.value), t.TempDir())
		if c.bad == "" {
			if len(ps) != 0 || spec.Run.ApprovalWait() != c.want {
				t.Errorf("%q: problems %+v, wait %v, want %v", c.value, ps, spec.Run.ApprovalWait(), c.want)
			}
			continue
		}
		if len(ps) != 1 || ps[0].Line != 6 || !strings.Contains(ps[0].Message, c.bad) {
			t.Errorf("%q: problems %+v, want one at line 6 containing %q", c.value, ps, c.bad)
		}
	}
}

// capabilities.mcp entries (M7-4, M7-5, M7-6, M7-14): every malformed entry is
// one Problem with its path and line. The head takes lines 1-4, so
// "capabilities:" is line 5, "mcp:" line 6 and the first entry starts at line 7.
func TestCheck_MCPEntries(t *testing.T) {
	head := "identity:\n  name: demo\n  provider: ollama\n  model: m\n"
	for _, c := range []struct {
		name string
		yaml string
		path string // "" = no problems
		line int
		text string
	}{
		{"remote with headers, tools and risk", "capabilities:\n  mcp:\n    - name: gh\n      url: https://api.example.com/mcp\n      headers:\n        Authorization: Bearer literal\n      tools: [search, read_issue]\n      risk: network\n", "", 0, ""},
		{"remote with risk execute", "capabilities:\n  mcp:\n    - name: gh\n      url: http://localhost:8080/mcp\n      risk: execute\n", "", 0, ""},
		{"local with args and risk", "capabilities:\n  mcp:\n    - name: fs\n      command: npx\n      args: [-y, server-fs]\n      risk: execute\n", "", 0, ""},
		{"local with risk none", "capabilities:\n  mcp:\n    - name: fs\n      command: npx\n      risk: none\n", "", 0, ""},
		{"local with risk write", "capabilities:\n  mcp:\n    - name: fs\n      command: npx\n      risk: write\n", "", 0, ""},
		{"existing flow-style remote entry", "capabilities:\n  mcp:\n    - { name: deepwiki, url: \"https://mcp.deepwiki.com/mcp\" }\n", "", 0, ""},
		{"name missing", "capabilities:\n  mcp:\n    - url: https://api.example.com/mcp\n", "capabilities.mcp[0]", 7, "name"},
		{"name duplicate", "capabilities:\n  mcp:\n    - name: gh\n      url: https://a.example.com/mcp\n    - name: gh\n      url: https://b.example.com/mcp\n", "capabilities.mcp[1].name", 9, "gh"},
		{"neither command nor url", "capabilities:\n  mcp:\n    - name: gh\n", "capabilities.mcp[0]", 7, "url"},
		{"both command and url", "capabilities:\n  mcp:\n    - name: gh\n      command: npx\n      url: https://api.example.com/mcp\n", "capabilities.mcp[0]", 7, "url"},
		{"url not http(s)", "capabilities:\n  mcp:\n    - name: gh\n      url: ftp://api.example.com/mcp\n", "capabilities.mcp[0].url", 8, "url"},
		{"url without host", "capabilities:\n  mcp:\n    - name: gh\n      url: https:///mcp\n", "capabilities.mcp[0].url", 8, "url"},
		{"headers on a command server", "capabilities:\n  mcp:\n    - name: fs\n      command: npx\n      headers:\n        X-Key: abc\n", "capabilities.mcp[0].headers", 9, "headers"},
		{"args on a url server", "capabilities:\n  mcp:\n    - name: gh\n      url: https://api.example.com/mcp\n      args: [-v]\n", "capabilities.mcp[0].args", 9, "args"},
		{"risk outside the enum", "capabilities:\n  mcp:\n    - name: fs\n      command: npx\n      risk: dangerous\n", "capabilities.mcp[0].risk", 9, "risk"},
		{"url server with risk none", "capabilities:\n  mcp:\n    - name: gh\n      url: https://api.example.com/mcp\n      risk: none\n", "capabilities.mcp[0].risk", 9, "risk"},
		{"url server with risk write", "capabilities:\n  mcp:\n    - name: gh\n      url: https://api.example.com/mcp\n      risk: write\n", "capabilities.mcp[0].risk", 9, "risk"},
		{"empty tool name", "capabilities:\n  mcp:\n    - name: gh\n      url: https://api.example.com/mcp\n      tools:\n        - search\n        - \"\"\n", "capabilities.mcp[0].tools[1]", 11, "tools"},
		{"typo key in an entry", "capabilities:\n  mcp:\n    - name: gh\n      url: https://api.example.com/mcp\n      header:\n        X-Key: abc\n", "", 9, "header"},
		// policy.network.allow (M7-6): the url's host must match a pattern, with
		// the semantics of the network policy (exact host or *.domain).
		{"host in the allowlist", "capabilities:\n  mcp:\n    - name: gh\n      url: https://api.example.com/mcp\npolicy:\n  network:\n    allow: [api.example.com]\n", "", 0, ""},
		{"host matched by a wildcard", "capabilities:\n  mcp:\n    - name: gh\n      url: https://api.example.com/mcp\npolicy:\n  network:\n    allow: [\"*.example.com\"]\n", "", 0, ""},
		{"uppercase host with a port", "capabilities:\n  mcp:\n    - name: gh\n      url: https://API.Example.com:8443/mcp\npolicy:\n  network:\n    allow: [api.example.com]\n", "", 0, ""},
		{"host not in the allowlist", "capabilities:\n  mcp:\n    - name: gh\n      url: https://api.other.org/mcp\npolicy:\n  network:\n    allow: [\"*.example.com\"]\n", "capabilities.mcp[0].url", 8, "api.other.org"},
		{"deny list only", "capabilities:\n  mcp:\n    - name: gh\n      url: https://api.example.com/mcp\npolicy:\n  network:\n    deny: [evil.org]\n", "", 0, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, ps := Check([]byte(head+c.yaml), t.TempDir())
			if c.line == 0 {
				if len(ps) != 0 {
					t.Errorf("problems %+v, want none", ps)
				}
				return
			}
			if len(ps) != 1 || ps[0].Path != c.path || ps[0].Line != c.line || !strings.Contains(ps[0].Message, c.text) {
				t.Errorf("problems %+v, want one at %q line %d containing %q", ps, c.path, c.line, c.text)
			}
		})
	}
}

// headers, tools and risk reach the decoded Spec.
func TestCheck_MCPRemoteFieldsDecoded(t *testing.T) {
	src := "identity:\n  name: demo\n  provider: ollama\n  model: m\ncapabilities:\n  mcp:\n    - name: gh\n      url: https://api.example.com/mcp\n      headers:\n        Authorization: Bearer literal\n      tools: [search, read_issue]\n      risk: network\n"
	spec, ps := Check([]byte(src), t.TempDir())
	if len(ps) != 0 || len(spec.Capabilities.MCP) != 1 {
		t.Fatalf("problems %+v, mcp %+v", ps, spec.Capabilities.MCP)
	}
	got := spec.Capabilities.MCP[0]
	if got.Headers["Authorization"] != "Bearer literal" || strings.Join(got.Tools, ",") != "search,read_issue" || got.Risk != "network" {
		t.Errorf("decoded entry = %+v", got)
	}
}

// context.notes (M9-9, M9-10, M9-16) and the names of its tools, which exist
// only with it. The head takes lines 1-4.
func TestCheck_Notes(t *testing.T) {
	const (
		head     = "identity:\n  name: demo\n  provider: ollama\n  model: m\n"
		on       = "context:\n  notes: { enabled: true }\n"
		script   = "capabilities:\n  tools:\n    - name: notes_write\n      command: ./x\n      schema: { type: object }\n"
		builtin  = "capabilities:\n  tools:\n    - name: notes_read\n"
		subagent = "capabilities:\n  tools: [delegate]\n  subagents:\n    - name: sub\n      description: d\n      tools: [notes_read, notes_write]\n"
	)
	for _, c := range []struct {
		name, yaml string
		path       string
		line       int // 0 = no problems
		text       string
	}{
		{"on", on, "", 0, ""},
		{"on with a path", "context:\n  notes: { enabled: true, path: data }\n", "", 0, ""},
		{"blank path", "context:\n  notes:\n    enabled: true\n    path: '  '\n", "context.notes.path", 8, "context.notes.path"},
		{"path alone", "context:\n  notes:\n    path: data\n", "context.notes.path", 7, "enabled"},
		{"path with enabled: false", "context:\n  notes:\n    enabled: false\n    path: data\n", "context.notes.path", 8, "enabled"},
		{"typo", "context:\n  notes:\n    enabld: true\n", "", 7, "enabld"},
		{"a script with the name, off", script, "", 0, ""},
		{"a script with the name, on", script + on, "capabilities.tools[0].name", 7, "notes_write"},
		{"declared as a built-in, off", builtin, "capabilities.tools[0]", 7, "context.notes"},
		{"declared as a built-in, on", builtin + on, "capabilities.tools[0]", 7, "context.notes"},
		{"tools of a subagent, on", subagent + on, "", 0, ""},
		{"tools of a subagent, off", strings.Replace(subagent, "notes_read, ", "", 1), "capabilities.subagents[0].tools", 10, "notes_write"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, ps := Check([]byte(head+c.yaml), t.TempDir())
			if c.line == 0 {
				if len(ps) != 0 {
					t.Errorf("problems %+v, want none", ps)
				}
				return
			}
			if len(ps) != 1 || ps[0].Path != c.path || ps[0].Line != c.line || !strings.Contains(ps[0].Message, c.text) {
				t.Errorf("problems %+v, want one at %q line %d containing %q", ps, c.path, c.line, c.text)
			}
		})
	}
	for _, name := range BuiltinTools() {
		if strings.HasPrefix(name, "notes_") {
			t.Errorf("%s is listed among the built-ins, which any manifest may declare", name)
		}
	}
}
