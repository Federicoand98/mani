package manifest

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Federicoand98/mani/core"
)

// writeManifest scrive un manifest temporaneo e ne ritorna il path.
func writeManifest(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "agent.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("scrittura manifest: %v", err)
	}
	return p
}

// ---------------------------------------------------------------------------
// La grammatica: gli 8 blocchi
// ---------------------------------------------------------------------------

// Round-trip completo: ogni chiave finisce nel blocco che le compete.
// Questo test DOCUMENTA la grammatica: se cambia, si aggiorna qui.
func TestManifest_EightBlocksRoundTrip(t *testing.T) {
	path := writeManifest(t, `
identity:
  name: nightly
  description: "manutenzione notturna"
  provider: anthropic
  model: claude-sonnet-5
  prompt: "Sei un agente."

capabilities:
  workspace: /tmp
  tools: [read, bash, planning, delegate]
  mcp:
    - { name: deepwiki, url: "https://example.invalid/sse" }
  subagents:
    - name: researcher
      description: "sola lettura"
      prompt: "Non modifichi nulla."
      tools: [read]

context:
  window: 128000
  inject: false
  compaction: { enabled: false, keep: 5 }
  notes: { enabled: true, path: ./notes/night }

output:
  schema:
    type: object
    properties:
      sentiment: { type: string }
    required: [sentiment]

policy:
  tools: { bash: ask, default: allow }
  rules:
    - { tool: bash, pattern: 'rm\s+-rf', action: deny, label: distruttivo }
  redact:
    - { pattern: 'sk-[A-Za-z0-9]{20,}', with: "***" }

limits:
  max_tokens: 50000
  max_tool_calls: 20
  max_duration: 2m
  max_iterations: 15
  tool_timeout: 15s
  subagent_depth: 3

run:
  triggers:
    - type: daily
      at: "02:00"
      name: nightly-report
      catch_up: true
      memory: persistent
      prompt: "report"
  scheduler:
    path: ./queue
    concurrency: 2
    max_pending: 128
    retry: { max_attempts: 5, backoff: 10s }

observability:
  tracing: false
  journal: { enabled: true, backend: sqlite, path: ./runs.db, retention: 200 }
`)

	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	// 1. identity
	if s.Identity.Name != "nightly" || s.Identity.Provider != "anthropic" ||
		s.Identity.Model != "claude-sonnet-5" || s.Identity.Prompt == "" ||
		s.Identity.Description == "" {
		t.Errorf("identity: %+v", s.Identity)
	}
	// 2. capabilities
	if s.Capabilities.Workspace != "/tmp" || len(s.Capabilities.Tools) != 4 ||
		len(s.Capabilities.MCP) != 1 || len(s.Capabilities.Subagents) != 1 {
		t.Errorf("capabilities: %+v", s.Capabilities)
	}
	if s.Capabilities.Subagents[0].Prompt == "" {
		t.Error("subagent.prompt non letto (era system_prompt)")
	}
	// 3. context
	if s.Context.Window != 128000 || s.Context.Inject || s.Context.Compaction.Enabled ||
		s.Context.Compaction.Keep != 5 || s.Context.Notes != (NotesSpec{Enabled: true, Path: "./notes/night"}) {
		t.Errorf("context: %+v", s.Context)
	}
	// 4. output
	if s.Output.Schema.Type != "object" || len(s.Output.Schema.Required) != 1 {
		t.Errorf("output: %+v", s.Output)
	}
	// 5. policy
	if s.Policy.Tools["bash"] != RiskPolicyAsk || s.Policy.Tools["default"] != RiskPolicyAllow ||
		len(s.Policy.Rules) != 1 || len(s.Policy.Redact) != 1 {
		t.Errorf("policy: %+v", s.Policy)
	}
	if s.Policy.Rules[0].Action != "deny" || s.Policy.Rules[0].Label != "distruttivo" {
		t.Errorf("policy.rules: %+v", s.Policy.Rules[0])
	}
	// 6. limits
	l := s.Limits
	if l.MaxTokens != 50000 || l.MaxToolCalls != 20 || l.MaxDuration != "2m" ||
		l.MaxIterations != 15 || l.ToolTimeout != "15s" || l.SubagentDepth != 3 {
		t.Errorf("limits: %+v", l)
	}
	// 7. run
	if len(s.Run.Triggers) != 1 || s.Run.Scheduler.Path != "./queue" ||
		s.Run.Scheduler.Concurrency != 2 || s.Run.Scheduler.Retry.MaxAttempts != 5 {
		t.Errorf("run: %+v", s.Run)
	}
	tr := s.Run.Triggers[0]
	if tr.Name != "nightly-report" || !tr.CatchUp || tr.Memory != "persistent" {
		t.Errorf("run.triggers[0]: %+v", tr)
	}
	// 8. observability
	if s.Observability.Tracing || !s.Observability.Journal.Enabled ||
		s.Observability.Journal.Backend != "sqlite" ||
		s.Observability.Journal.Retention != 200 {
		t.Errorf("observability: %+v", s.Observability)
	}
}

func TestValidate_JournalBackend(t *testing.T) {
	s := Default()
	s.Observability.Journal.Enabled = true
	s.Observability.Journal.Path = filepath.Join(t.TempDir(), "runs.db")

	s.Observability.Journal.Backend = "unknown"
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "backend") {
		t.Fatalf("unknown journal backend should be rejected: %v", err)
	}

	s.Observability.Journal.Backend = "sqlite"
	s.Observability.Journal.Path = ""
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "requires path") {
		t.Fatalf("SQLite without a path should be rejected: %v", err)
	}
}

// Il manifest minimo: solo identity + capabilities, tutto il resto ai default.
func TestManifest_MinimalLoads(t *testing.T) {
	path := writeManifest(t, `
identity:
  provider: ollama
  model: m
capabilities:
  tools: [read]
`)
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(s.Capabilities.Tools) != 1 {
		t.Errorf("tools: %+v", s.Capabilities.Tools)
	}
}

// ---------------------------------------------------------------------------
// Rottura netta: le chiavi della vecchia grammatica devono FALLIRE
// ---------------------------------------------------------------------------

// KnownFields(true) è la rete di sicurezza della fase 31: un manifest vecchio
// deve dare un errore che NOMINA la chiave, non partire in silenzio.
func TestManifest_LegacyKeysRejected(t *testing.T) {
	legacy := map[string]string{
		"permissions":    "permissions:\n  bash: deny\n",
		"guardrails":     "guardrails:\n  deny: []\n",
		"budget":         "budget:\n  max_tokens: 10\n",
		"queue":          "queue:\n  concurrency: 2\n",
		"features":       "features:\n  planning: true\n",
		"triggers":       "triggers: []\n",
		"tools":          "tools: [read]\n",
		"system_prompt":  "system_prompt: ciao\n",
		"provider":       "provider: ollama\n",
		"output_schema":  "output_schema:\n  type: object\n",
		"context_window": "context_window: 1000\n",
		"mcpservers":     "mcpservers: []\n",
	}

	for key, body := range legacy {
		t.Run(key, func(t *testing.T) {
			_, err := Load(writeManifest(t, body))
			if err == nil {
				t.Fatalf("la chiave legacy %q doveva essere rifiutata", key)
			}
			if !strings.Contains(err.Error(), key) {
				t.Errorf("l'errore deve nominare %q, ottenuto: %v", key, err)
			}
		})
	}
}

// Una chiave sconosciuta DENTRO un tool: KnownFields non ci arriva (UnmarshalYAML
// custom apre un decoder nuovo), quindi la verifica è manuale. È la stessa classe
// di bug di `mcp:` invece di `mcpservers:`.
func TestManifest_UnknownFieldInsideToolRejected(t *testing.T) {
	_, err := Load(writeManifest(t, `
identity: { provider: ollama, model: m }
capabilities:
  tools:
    - name: custom
      command: ./x.sh
      scheme: { type: object }
`))
	if err == nil {
		t.Fatal("un campo sconosciuto dentro un tool deve essere rifiutato")
	}
	if !strings.Contains(err.Error(), "scheme") {
		t.Errorf("l'errore deve nominare 'scheme', ottenuto: %v", err)
	}
}

// ---------------------------------------------------------------------------
// ToolRef eterogeneo (scalare + oggetto) con KnownFields attivo
// ---------------------------------------------------------------------------

func TestToolRef_ScalarAndObjectCoexist(t *testing.T) {
	s, err := Load(writeManifest(t, `
identity: { provider: ollama, model: m }
capabilities:
  tools:
    - read
    - name: fetch
      description: "scarica"
      command: ./x.sh
      risk: none
      schema:
        type: object
        properties:
          symbol: { type: string }
        required: [symbol]
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	tools := s.Capabilities.Tools
	if len(tools) != 2 {
		t.Fatalf("attesi 2 tool, ottenuti %d", len(tools))
	}
	if tools[0].Name != "read" || tools[0].IsSubprocess() {
		t.Errorf("tool[0] atteso built-in 'read': %+v", tools[0])
	}
	if tools[1].Name != "fetch" || !tools[1].IsSubprocess() {
		t.Errorf("tool[1] atteso subprocess 'fetch': %+v", tools[1])
	}
	if tools[1].Schema.Type != "object" || tools[1].Risk != "none" {
		t.Errorf("tool[1] schema/risk non letti: %+v", tools[1])
	}
}

// ---------------------------------------------------------------------------
// Default
// ---------------------------------------------------------------------------

func TestDefaultSpec_Values(t *testing.T) {
	s := Default()
	if !s.Context.Inject {
		t.Error("context.inject deve essere true di default")
	}
	if !s.Context.Compaction.Enabled || s.Context.Compaction.Keep != 20 {
		t.Errorf("compaction default: %+v", s.Context.Compaction)
	}
	if s.Context.Notes.Enabled {
		t.Error("context.notes must be off by default")
	}
	if !s.Observability.Tracing {
		t.Error("observability.tracing deve essere true di default")
	}
	if s.Limits.SubagentDepth != 5 {
		t.Errorf("subagent_depth default = %d, atteso 5", s.Limits.SubagentDepth)
	}
	// i tool NON hanno default impliciti: planning/delegate vanno dichiarati (fase 31, G2)
	if len(s.Capabilities.Tools) != 0 {
		t.Errorf("nessun tool implicito atteso, ottenuti %+v", s.Capabilities.Tools)
	}
}

// Un valore esplicito deve vincere sul default (Load parte da Default).
func TestManifest_ExplicitFalseOverridesDefault(t *testing.T) {
	s, err := Load(writeManifest(t, `
identity: { provider: ollama, model: m }
context:
  inject: false
observability:
  tracing: false
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if s.Context.Inject {
		t.Error("inject: false esplicito deve vincere sul default true")
	}
	if s.Observability.Tracing {
		t.Error("tracing: false esplicito deve vincere sul default true")
	}
}

// ---------------------------------------------------------------------------
// Validate: i casi negativi
// ---------------------------------------------------------------------------

func TestValidate_Rejects(t *testing.T) {
	base := func() Spec {
		s := Default()
		s.Identity.Provider = "ollama"
		return s
	}

	cases := map[string]func(*Spec){
		"tool sconosciuto": func(s *Spec) {
			s.Capabilities.Tools = []ToolRef{{Name: "nonexistent"}}
		},
		"tool duplicato": func(s *Spec) {
			s.Capabilities.Tools = []ToolRef{{Name: "read"}, {Name: "read"}}
		},
		"subprocess senza schema": func(s *Spec) {
			s.Capabilities.Tools = []ToolRef{{Name: "x", Command: "./x"}}
		},
		"policy.tools valore invalido": func(s *Spec) {
			s.Policy.Tools = map[string]RiskPolicy{"bash": "maybe"}
		},
		"policy.rules regex invalida": func(s *Spec) {
			s.Policy.Rules = []RuleSpec{{Tool: "bash", Pattern: "["}}
		},
		"policy.redact regex invalida": func(s *Spec) {
			s.Policy.Redact = []RedactSpec{{Pattern: "[", With: "x"}}
		},
		"output.schema non object": func(s *Spec) {
			s.Output.Schema.Type = "string"
		},
		"trigger memory invalida": func(s *Spec) {
			s.Run.Triggers = []TriggerSpec{{Type: "daily", At: "02:00", Memory: "boh"}}
		},
		"trigger type invalido": func(s *Spec) {
			s.Run.Triggers = []TriggerSpec{{Type: "sometimes"}}
		},
		"daily trigger without a time": func(s *Spec) {
			s.Run.Triggers = []TriggerSpec{{Type: "daily", Prompt: "x"}}
		},
		"daily trigger with a timezone suffix": func(s *Spec) {
			s.Run.Triggers = []TriggerSpec{{Type: "daily", At: "09:00 UTC", Prompt: "x"}}
		},
	}

	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			s := base()
			mutate(&s)
			if err := s.Validate(); err == nil {
				t.Errorf("Validate doveva rifiutare: %s", name)
			}
		})
	}
}

func TestValidate_AcceptsKnownTools(t *testing.T) {
	s := Default()
	s.Capabilities.Tools = []ToolRef{
		{Name: "read"},
		{Name: "edit"},
		{Name: "write"},
		{Name: "bash"},
		{Name: "planning"},
		{Name: "delegate"},
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("i sei built-in devono passare: %v", err)
	}
}

// ---------------------------------------------------------------------------
// planning e delegate sono TOOL (fase 31, G2)
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// Gli esempi del repo devono restare validi (in fase 30 ne erano rotti tre)
// ---------------------------------------------------------------------------

// Every example in the tree must load, subdirectories included: an example
// that no longer parses is worse than no example, and the ones under
// _examples/flow and _examples/idea-letters were invisible to this test.
// A *.flow.yaml is loaded as a flow, which also loads the agents it names.
func TestExamples_AllLoad(t *testing.T) {
	var manifests, flows []string
	err := filepath.WalkDir("../_examples", func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir():
			return nil
		}
		switch {
		case strings.HasSuffix(path, ".flow.yaml"):
			flows = append(flows, path)
		case strings.HasSuffix(path, ".yaml"), strings.HasSuffix(path, ".yml"):
			manifests = append(manifests, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if len(manifests) == 0 || len(flows) == 0 {
		t.Fatalf("found %d manifests and %d flows under ../_examples", len(manifests), len(flows))
	}

	name := func(p string) string {
		rel, err := filepath.Rel("../_examples", p)
		if err != nil {
			return filepath.Base(p)
		}
		return rel
	}

	for _, p := range manifests {
		t.Run(name(p), func(t *testing.T) {
			spec, err := Load(p)
			if err != nil {
				t.Fatalf("does not load: %v", err)
			}
			// A warning in an example is a bad example: whatever it suggests,
			// someone will copy it.
			if w := spec.Warnings(); len(w) > 0 {
				t.Errorf("loads with warnings: %q", w)
			}
			// It reports only what is new: Notes last, a persistent memory does not.
			if name(p) == "queue.yaml" && (!spec.Context.Notes.Enabled ||
				slices.ContainsFunc(spec.Run.Triggers, func(tr TriggerSpec) bool { return tr.Memory == "persistent" })) {
				t.Error("want context.notes in place of memory: persistent")
			}
		})
	}

	for _, p := range flows {
		t.Run(name(p), func(t *testing.T) {
			if _, err := LoadFlow(p, nil); err != nil {
				t.Errorf("does not load: %v", err)
			}
		})
	}
}

func TestRiskLevel_String_CoversAllLevels(t *testing.T) {
	cases := map[core.RiskLevel]string{
		core.RiskNone: "none", core.RiskNetwork: "network",
		core.RiskWrite: "write", core.RiskExecute: "execute",
	}
	for level, want := range cases {
		if got := level.String(); got != want {
			t.Errorf("RiskLevel(%d).String() = %q, want %q", level, got, want)
		}
	}
}

func TestRiskNetwork_IsNotRiskNone(t *testing.T) {
	if core.RiskNetwork == core.RiskNone {
		t.Fatal("RiskNetwork must differ from RiskNone")
	}
}

// ---------------------------------------------------------------------------
// ${VAR} expansion
// ---------------------------------------------------------------------------

func TestExpandEnvString(t *testing.T) {
	t.Setenv("MANI_TEST_TOKEN", "s3cr3t")
	t.Setenv("MANI_TEST_HOST", "example.com")
	t.Setenv("MANI_TEST_EMPTY", "")

	cases := []struct {
		name    string
		in      string
		want    string
		wantErr []string // substrings the error must contain
	}{
		{name: "single reference", in: "${MANI_TEST_TOKEN}", want: "s3cr3t"},
		{name: "reference inside a longer string", in: "Bearer ${MANI_TEST_TOKEN}!", want: "Bearer s3cr3t!"},
		{name: "several references", in: "${MANI_TEST_HOST}/${MANI_TEST_TOKEN}", want: "example.com/s3cr3t"},
		{name: "the same reference twice", in: "${MANI_TEST_TOKEN}${MANI_TEST_TOKEN}", want: "s3cr3ts3cr3t"},
		{name: "no reference at all", in: "plain text", want: "plain text"},

		// Without braces there is no expansion: a bare $VAR would false-positive
		// in every bash command and every regex pattern in policy.rules.
		{name: "bare dollar is left alone", in: "$MANI_TEST_TOKEN", want: "$MANI_TEST_TOKEN"},
		{name: "shell syntax is left alone", in: "rm -rf $HOME/tmp", want: "rm -rf $HOME/tmp"},
		{name: "not an identifier, left literal", in: "${9NOPE}", want: "${9NOPE}"},
		{name: "unclosed brace is left literal", in: "${MANI_TEST_TOKEN", want: "${MANI_TEST_TOKEN"},

		{
			name:    "an undefined variable is an error",
			in:      "${MANI_TEST_MISSING}",
			wantErr: []string{"MANI_TEST_MISSING", "not set", "line 7"},
		},
		{
			// All of them at once: fixing one variable per run would be a
			// miserable way to bring up a manifest.
			name:    "the error lists every missing variable",
			in:      "${MANI_TEST_MISSING_A}/${MANI_TEST_MISSING_B}",
			wantErr: []string{"MANI_TEST_MISSING_A", "MANI_TEST_MISSING_B"},
		},
		{
			// Known gap: only an *undefined* variable is an error. One that is
			// defined and empty expands to nothing, so `export TOKEN=` still
			// yields a blank token here.
			name: "defined but empty expands to nothing",
			in:   "token: ${MANI_TEST_EMPTY}",
			want: "token: ",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := expandEnvString(tc.in, 7)

			if len(tc.wantErr) > 0 {
				if err == nil {
					t.Fatalf("expandEnvString(%q) = %q, want an error", tc.in, got)
				}
				for _, want := range tc.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q does not mention %q", err, want)
					}
				}
				return
			}

			if err != nil {
				t.Fatalf("expandEnvString(%q): %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("expandEnvString(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestLoadManifest_EnvExpansion(t *testing.T) {
	t.Setenv("MANI_TEST_MODEL", "qwen3.5:9b")
	t.Setenv("MANI_TEST_TOKEN", "s3cr3t")

	s, err := Load(writeManifest(t, `
identity:
  provider: ollama
  model: ${MANI_TEST_MODEL}
  prompt: |
    Never expand ${MANI_TEST_TOKEN} in here.
capabilities:
  tools:
    - name: deploy
      command: ./deploy.sh
      schema:
        type: object
        properties:
          target: { type: string }
        required: [target]
      env:
        API_TOKEN: ${MANI_TEST_TOKEN}
        ${MANI_TEST_MODEL}: literal-key
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if s.Identity.Model != "qwen3.5:9b" {
		t.Errorf("identity.model = %q, want the expanded value", s.Identity.Model)
	}

	// A block scalar is prose: identity.prompt keeps its ${} verbatim, or a
	// prompt that talks about shell syntax would be silently rewritten.
	if !strings.Contains(s.Identity.Prompt, "${MANI_TEST_TOKEN}") {
		t.Errorf("identity.prompt was expanded: %q", s.Identity.Prompt)
	}

	env := s.Capabilities.Tools[0].Env
	if env["API_TOKEN"] != "s3cr3t" {
		t.Errorf("env[API_TOKEN] = %q, want the expanded value", env["API_TOKEN"])
	}
	// Keys are structure, not data: they are never expanded.
	if _, ok := env["${MANI_TEST_MODEL}"]; !ok {
		t.Errorf("the key was expanded, env = %v", env)
	}
}

// withSecrets installs a LookupSecret backed by a map for the duration of the
// test and restores the previous one afterwards. calls counts the lookups.
func withSecrets(t *testing.T, secrets map[string]string) *int {
	t.Helper()
	prev := LookupSecret
	t.Cleanup(func() { LookupSecret = prev })
	calls := new(int)
	LookupSecret = func(name string) (string, bool) {
		*calls++
		v, ok := secrets[name]
		return v, ok
	}
	return calls
}

func TestExpandEnvString_Secrets(t *testing.T) {
	t.Setenv("MANI_TEST_SHARED", "from-env")
	t.Setenv("MANI_TEST_SHARED_EMPTY", "")

	cases := []struct {
		name    string
		in      string
		want    string
		wantErr []string
	}{
		{name: "a secret is used when the env var is absent", in: "Bearer ${MANI_TEST_ONLY_SECRET}", want: "Bearer from-secret"},
		{name: "the environment wins over a secret of the same name", in: "${MANI_TEST_SHARED}", want: "from-env"},
		{name: "an env var defined but empty still wins over a secret", in: "[${MANI_TEST_SHARED_EMPTY}]", want: "[]"},
		{
			name:    "absent in both is an error that points at Secrets",
			in:      "${MANI_TEST_NOWHERE}",
			wantErr: []string{"MANI_TEST_NOWHERE", "not set", "line 7", "Secret"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withSecrets(t, map[string]string{
				"MANI_TEST_ONLY_SECRET":  "from-secret",
				"MANI_TEST_SHARED":       "from-secret",
				"MANI_TEST_SHARED_EMPTY": "from-secret",
			})
			got, err := expandEnvString(tc.in, 7)

			if len(tc.wantErr) > 0 {
				if err == nil {
					t.Fatalf("expandEnvString(%q) = %q, want an error", tc.in, got)
				}
				for _, want := range tc.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q does not mention %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("expandEnvString(%q): %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("expandEnvString(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// The environment is consulted first: when it has the variable, the Secrets
// are never asked.
func TestExpandEnvString_EnvDoesNotConsultSecrets(t *testing.T) {
	t.Setenv("MANI_TEST_SHARED", "from-env")
	calls := withSecrets(t, map[string]string{"MANI_TEST_SHARED": "from-secret"})

	if _, err := expandEnvString("${MANI_TEST_SHARED}", 1); err != nil {
		t.Fatalf("expandEnvString: %v", err)
	}
	if *calls != 0 {
		t.Errorf("LookupSecret called %d times, want 0 when the env var is set", *calls)
	}
}

// No Secrets configured: an absent variable is an error, as before.
func TestExpandEnvString_NilLookupSecret(t *testing.T) {
	prev := LookupSecret
	t.Cleanup(func() { LookupSecret = prev })
	LookupSecret = nil

	_, err := expandEnvString("${MANI_TEST_NOWHERE}", 3)
	if err == nil {
		t.Fatal("expected an error for a variable absent from env with no Secrets")
	}
	for _, want := range []string{"MANI_TEST_NOWHERE", "not set", "line 3"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

func TestCheck_ExpandsSecret(t *testing.T) {
	withSecrets(t, map[string]string{"MANI_TEST_SECRET_MODEL": "qwen3.5:9b"})

	spec, ps := Check([]byte(`
identity:
  provider: ollama
  model: ${MANI_TEST_SECRET_MODEL}
`), t.TempDir())
	for _, p := range ps {
		if strings.Contains(p.Message, "MANI_TEST_SECRET_MODEL") {
			t.Fatalf("Check reported %v, want the secret to resolve the variable", p)
		}
	}
	if spec.Identity.Model != "qwen3.5:9b" {
		t.Errorf("identity.model = %q, want the secret value", spec.Identity.Model)
	}
}

func TestLoadManifest_UndefinedEnvIsAnError(t *testing.T) {
	_, err := Load(writeManifest(t, `
identity:
  provider: ollama
  model: ${MANI_TEST_DEFINITELY_MISSING}
`))
	if err == nil {
		t.Fatal("expected an error for an undefined variable")
	}
	if !strings.Contains(err.Error(), "MANI_TEST_DEFINITELY_MISSING") {
		t.Errorf("error %q does not name the missing variable", err)
	}
}

// ---------------------------------------------------------------------------
// Webhook triggers: manifest rules
// ---------------------------------------------------------------------------

func TestValidate_WebhookTriggers(t *testing.T) {
	base := func(triggers ...TriggerSpec) Spec {
		s := Default()
		s.Identity.Provider = "ollama"
		s.Run.Triggers = triggers
		return s
	}
	hook := func(addr, path string) TriggerSpec {
		return TriggerSpec{Type: "webhook", Addr: addr, Path: path, Prompt: "x"}
	}

	t.Run("two routes on one listener", func(t *testing.T) {
		s := base(hook("127.0.0.1:8099", "/deploy"), hook("", "/alert"))
		if err := s.Validate(); err != nil {
			t.Errorf("Validate: %v", err)
		}
	})

	t.Run("the same addr repeated is fine", func(t *testing.T) {
		s := base(hook("127.0.0.1:8099", "/deploy"), hook("127.0.0.1:8099", "/alert"))
		if err := s.Validate(); err != nil {
			t.Errorf("Validate: %v", err)
		}
	})

	t.Run("duplicate path is rejected", func(t *testing.T) {
		s := base(hook("127.0.0.1:8099", "/deploy"), hook("", "/deploy"))
		if err := s.Validate(); err == nil {
			t.Error("two triggers on the same path must be rejected")
		}
	})

	// Both default to /hook, so the collision is only visible after the default
	// is applied: this is why the check uses HookPath and not Path.
	t.Run("two default paths collide", func(t *testing.T) {
		s := base(hook("127.0.0.1:8099", ""), hook("", ""))
		if err := s.Validate(); err == nil {
			t.Error("two triggers defaulting to /hook must be rejected")
		}
	})

	// The daemon starts one listener: a second addr would be a webhook that
	// never answers.
	t.Run("divergent addr is rejected", func(t *testing.T) {
		s := base(hook("127.0.0.1:8099", "/deploy"), hook("127.0.0.1:9000", "/alert"))
		if err := s.Validate(); err == nil {
			t.Error("webhook triggers with different addr must be rejected")
		}
	})

	t.Run("path without a leading slash is rejected", func(t *testing.T) {
		s := base(hook("127.0.0.1:8099", "deploy"))
		if err := s.Validate(); err == nil {
			t.Error("a path not starting with / must be rejected")
		}
	})
}

func TestTriggerSpec_HookPath(t *testing.T) {
	if got := (TriggerSpec{}).HookPath(); got != "/hook" {
		t.Errorf("HookPath() = %q, want the /hook default", got)
	}
	if got := (TriggerSpec{Path: "/deploy"}).HookPath(); got != "/deploy" {
		t.Errorf("HookPath() = %q", got)
	}
}

func TestSpec_NotesPath(t *testing.T) {
	for _, tc := range []struct {
		name, path, file string
		want             string
	}{
		{"Night", "data/mine", "a.yaml", "data/mine"},
		{"Night", "", "a.yaml", filepath.Join("notes", "night")},
		{"Disk  &  Memory_2 v-1", "", "", filepath.Join("notes", "disk-memory_2-v-1")},
		{"a/../../b", "", "", filepath.Join("notes", "a-b")},
		{"", "", filepath.Join("agents", "Disk Watch.yaml"), filepath.Join("notes", "disk-watch")},
		{"", "", "", ""},
	} {
		byFile := Spec{Identity: IdentitySpec{Name: tc.name}, File: tc.file, Context: ContextSpec{Notes: NotesSpec{Enabled: true, Path: tc.path}}}
		byPath := byFile
		byPath.File, byPath.Path = "", tc.file
		for _, s := range []Spec{byFile, byPath} {
			if got := s.NotesPath(); got != tc.want {
				t.Errorf("name %q, path %q, File %q, Path %q: %q, want %q", tc.name, tc.path, s.File, s.Path, got, tc.want)
			}
		}
	}
}
