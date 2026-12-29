package workspace

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/config"
	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/session"
	"github.com/Federicoand98/mani/tool"
)

// agentBuilder is the included agent that drafts new ones (M8.5-18). It has no
// file: this name calls it from a chat, and stands for its path in AgentRef.
const agentBuilder = "agent-builder"

// proposeAgent is its only tool. It writes nothing: a click of the user saves (M8.5-19).
const proposeAgent = "propose_agent"

//go:embed agent-builder.yaml
var agentBuilderYAML []byte

var agentNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// includedBuilder is agent-builder on the given model. calledByAgent says that
// another agent delegates to it, so nobody can answer its questions.
func (s *Server) includedBuilder(provider, model string, calledByAgent bool) (manifest.Spec, error) {
	spec, err := s.included(agentBuilderYAML, agentBuilder)
	if err != nil {
		return spec, err
	}
	agents, err := s.folderAgents()
	if err != nil {
		return spec, err
	}
	names := []string{assistantAgent, agentBuilder}
	for _, a := range agents {
		names = append(names, a.Name)
	}
	spec.Identity.Provider, spec.Identity.Model = provider, model
	spec.Identity.Prompt += fmt.Sprintf("\nUnless the user names another model, write provider: %s and model: %s.\nNames already taken: %s.\n",
		provider, model, strings.Join(names, ", "))
	if calledByAgent {
		spec.Identity.Prompt += "Another agent called you and nobody can answer questions: decide, and list what you assumed.\n"
	} else {
		spec.Identity.Prompt += "The user called you and can answer. If something essential is missing, ask at most three short questions first; if you can guess, propose and list what you assumed.\n"
	}
	return spec, nil
}

// acquireBuilder returns the Runtime of agent-builder for one message of sess.
func (s *Server) acquireBuilder(ctx context.Context, st session.Store, sess *session.Session) (*app.Runtime, func(), error) {
	provider, model := s.answeringModel(sess)
	if msg := checkModel(provider, model); msg != "" {
		return nil, nil, errors.New(msg)
	}
	spec, err := s.includedBuilder(provider, model, false)
	if err != nil {
		return nil, nil, err
	}
	rt, err := buildAgent(ctx, spec)
	if err != nil {
		return nil, nil, fmt.Errorf("%s cannot start: %w", agentBuilder, err)
	}
	rt.WithTool(s.proposeTool())
	rt.WithSessionStore(conversationsOnly{st})
	return rt, rt.Close, nil
}

// answeringModel is the model of whoever answers a conversation: the one its
// agent names, else the one picked in the chat.
func (s *Server) answeringModel(sess *session.Session) (provider, model string) {
	rel := sess.Agent
	if rel == assistantAgent {
		rel = assistantFile
	}
	if spec, ok := s.validAgent(rel); ok && (sess.Model == "" || spec.Identity.Provider != "" || spec.Identity.Model != "") {
		return modelOf(spec)
	}
	return sess.Provider, sess.Model
}

// modelOf is the model app.Build gives spec: what it leaves out comes from config.json.
func modelOf(spec manifest.Spec) (provider, model string) {
	provider, model = spec.Identity.Provider, spec.Identity.Model
	cfg, err := config.Load()
	if err != nil {
		return provider, model
	}
	return pick(provider, cfg.Provider), pick(model, cfg.ProviderModel(pick(provider, cfg.Provider)))
}

func (s *Server) proposeTool() tool.Tool {
	text := func(about string) tool.PropertySchema {
		return tool.PropertySchema{Type: "string", Description: about}
	}
	return tool.New(tool.ToolSchema{
		Name: proposeAgent,
		Description: "Checks the manifest of a new agent and shows it to the user as a draft, which only they can save. " +
			"Answers with every problem to correct when there are any.",
		InputSchema: tool.InputSchema{
			Type: "object",
			Properties: map[string]tool.PropertySchema{
				"manifest": text("The whole manifest, in YAML."),
				"summary":  text("What the agent will do, in one or two plain sentences, in the user's language."),
				"assumptions": {Type: "array", Items: &tool.PropertySchema{Type: "string"},
					Description: "What you decided without being told, one short sentence each. Empty if nothing."},
			},
			Required: []string{"manifest", "summary", "assumptions"},
		},
	}, core.RiskNone, func(ctx context.Context, input map[string]any) (string, error) {
		yaml, _ := input["manifest"].(string)
		yaml = strings.ReplaceAll(yaml, "\r\n", "\n")
		name, problems := s.checkProposal([]byte(yaml))
		if len(problems) > 0 {
			return "", fmt.Errorf("the draft was not shown, correct these problems and propose it again:\n- %s", strings.Join(problems, "\n- "))
		}
		d := session.AgentDraft{Name: name, Path: agentPath(name), Text: yaml, Assumptions: []string{}}
		d.Summary, _ = input["summary"].(string)
		switch v := input["assumptions"].(type) {
		case []any:
			for _, a := range v {
				d.Assumptions = append(d.Assumptions, fmt.Sprint(a))
			}
		case string: // from a model that does not follow the schema
			if v != "" {
				d.Assumptions = append(d.Assumptions, v)
			}
		}
		if log, ok := ctx.Value(draftLogKey{}).(*draftLog); ok {
			log.add(ctx, d)
		}
		return "The user sees the draft in the chat, with a Save button. Nothing is saved yet. " +
			"Say so in one or two sentences, without repeating the manifest.", nil
	})
}

func agentPath(name string) string { return "agents/" + name + ".yaml" }

// checkProposal returns the name of the proposed agent and everything the model
// has to correct. Its answer never holds the value of a ${VAR}.
func (s *Server) checkProposal(text []byte) (name string, problems []string) {
	agents, err := s.folderAgents()
	if err != nil {
		return "", []string{err.Error()}
	}
	cites := func(file string) bool {
		abs := filepath.Join(s.opt.Dir, "agents", filepath.FromSlash(file))
		return slices.ContainsFunc(agents, func(a app.AgentRef) bool { return a.File == abs })
	}
	if problems = notSelfContained(text, cites); len(problems) > 0 {
		return "", problems // checking would read files, or expand a Secret into a message
	}
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	var head struct {
		Identity struct{ Name string }
	}
	_ = yaml.Unmarshal(text, &head) // a text that does not parse is reported below
	name = head.Identity.Name
	rel := agentPath("draft")
	if agentNameRe.MatchString(name) {
		rel = agentPath(name)
	}
	abs, err := s.resolve(rel, true)
	if err != nil {
		return name, []string{err.Error()}
	}
	spec, ps := manifest.CheckFile(text, abs)
	for _, p := range ps {
		if p.Line > 0 {
			add("line %d: %s", p.Line, p.Message)
		} else {
			add("%s", p.Message)
		}
	}
	if len(ps) > 0 && ps[0].Path == "" {
		return name, problems // no Spec to say more about
	}

	switch {
	case !agentNameRe.MatchString(name):
		add("identity.name: use 1-64 letters, digits, hyphens or underscores")
	case strings.EqualFold(name, assistantAgent) || strings.EqualFold(name, agentBuilder):
		add("identity.name: %q is reserved by mani, pick another name", name)
	default:
		_, statErr := os.Lstat(abs)
		if statErr == nil || slices.ContainsFunc(agents, func(a app.AgentRef) bool { return strings.EqualFold(a.Name, name) }) {
			add("identity.name: an agent called %q already exists, pick another name (the user can change that one in the workbench)", name)
		}
	}
	if id := spec.Identity; id.Provider == "" || id.Model == "" {
		add("identity.provider and identity.model are required")
	} else if msg := checkModel(id.Provider, id.Model); msg != "" {
		add("identity.provider %q: %s", id.Provider, msg)
	}
	if strings.TrimSpace(spec.Identity.Prompt) == "" {
		add("identity.prompt is required")
	}
	return name, append(problems, withoutAsking(spec)...)
}

// safeTools do nothing outside the workspace that a person should confirm.
var safeTools = map[string]bool{"read": true, "glob": true, "grep": true, "planning": true, "delegate": true}

// withoutAsking lists the tools with a risk that the policy would let run on their
// own: a draft starts from "ask" (M8.5-19). A tool with no risk is never asked for,
// so a command or a server may not declare none.
func withoutAsking(spec manifest.Spec) (problems []string) {
	policy := spec.Policy.Tools
	allowed := func(name string) bool {
		p, ok := policy[name]
		if !ok {
			p, ok = policy["default"]
		}
		return !ok || p == manifest.RiskPolicyAllow
	}
	noRisk := func(r manifest.RiskName) bool { return r != "" && r.Core() == core.RiskNone } // a misspelt one too
	reported, builtin := map[string]bool{}, map[string]bool{}
	for _, t := range spec.Capabilities.Tools {
		if !t.IsSubprocess() {
			builtin[t.Name] = true
		} else if noRisk(t.Risk) {
			problems = append(problems, fmt.Sprintf("capabilities.tools: the risk of %q must be write, execute or network, or mani would never ask", t.Name))
		}
		if (t.IsSubprocess() || !safeTools[t.Name]) && allowed(t.Name) {
			reported[t.Name] = true
			problems = append(problems, fmt.Sprintf("policy.tools.%s must be ask or deny: the tool has a risk", t.Name))
		}
	}
	for _, m := range spec.Capabilities.MCP {
		if noRisk(m.Risk) {
			problems = append(problems, fmt.Sprintf("capabilities.mcp: the risk of %q must be write, execute or network, or mani would never ask", m.Name))
		}
		if allowed("default") {
			problems = append(problems, fmt.Sprintf("policy.tools.default must be ask or deny: the tools of the MCP server %q have a risk", m.Name))
		}
	}
	// A name that no built-in of this agent has could be that of an MCP tool.
	var names []string
	for name, p := range policy {
		if p == manifest.RiskPolicyAllow && name != "default" && !(safeTools[name] && builtin[name]) && !reported[name] {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		problems = append(problems, fmt.Sprintf("policy.tools.%s must be ask or deny: only read, glob, grep, planning and delegate may be allow, when they are in capabilities.tools", name))
	}
	return problems
}

var (
	varRe = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}`)
	// secretAt is where a manifest needs a Secret: strings that no problem repeats.
	secretAt = regexp.MustCompile(`^\.(capabilities\.(mcp\[\]\.headers|tools\[\]\.env)\.[^.]+|run\.triggers\[\]\.token)$`)
)

// notSelfContained finds what would make a draft mean more than the user reads in
// it: other files, Secrets out of place, and YAML that the console and mani may
// read in different ways, which would hide a tool or a schedule from the card.
// cites says whether a file, relative to agents/, is a valid agent of the folder.
func notSelfContained(text []byte, cites func(file string) bool) (problems []string) {
	if bytes.ContainsAny(text, "\r\u0085\u2028\u2029\uFEFF") {
		return []string{"use only plain line breaks, and no byte order mark"}
	}
	add := func(n *yaml.Node, msg string) {
		problems = append(problems, fmt.Sprintf("line %d: %s", n.Line, msg))
	}
	var walk func(n *yaml.Node, at string)
	walk = func(n *yaml.Node, at string) {
		if n.Kind == yaml.AliasNode || n.Anchor != "" || n.Tag == "!!merge" {
			add(n, "anchors, aliases and << are not allowed in a draft: write the values out")
			return
		}
		if n.Tag == "!include" {
			add(n, "!include is not allowed in a draft: write the text out")
			return
		}
		if n.Style&yaml.TaggedStyle != 0 {
			add(n, "YAML tags (!!) are not allowed in a draft")
			return
		}
		if at == ".capabilities.subagents[].agent" && !cites(n.Value) {
			add(n, "capabilities.subagents[].agent must be a valid agent of this folder, as a path from agents/")
			return
		}
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				walk(n.Content[i], at+".key")
				walk(n.Content[i+1], at+"."+n.Content[i].Value)
			}
		case yaml.SequenceNode:
			for _, c := range n.Content {
				walk(c, at+"[]")
			}
		case yaml.DocumentNode:
			for _, c := range n.Content {
				walk(c, at)
			}
		case yaml.ScalarNode:
			// mani leaves block scalars, such as a prompt, as they are written.
			if n.Style != yaml.LiteralStyle && n.Style != yaml.FoldedStyle && varRe.MatchString(n.Value) && !secretAt.MatchString(at) {
				add(n, varRe.FindString(n.Value)+" is out of place: a variable is only for the headers of an MCP server, the token of a webhook and the env of a tool")
			}
		}
	}
	dec := yaml.NewDecoder(bytes.NewReader(text))
	var doc, more yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return []string{"the manifest is empty"}
		}
		return []string{err.Error()}
	}
	walk(&doc, "")
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		problems = append(problems, "write one manifest, in one YAML document")
	}
	return problems
}

// --- drafts of a reply -------------------------------------------------------

type draftLogKey struct{}

// draftLog holds the drafts of one reply until the chat shows them, after the call
// they come from: a tool runs ahead of the events of its run.
type draftLog struct {
	mu      sync.Mutex
	waiting []proposedDraft
}

type proposedDraft struct {
	// id is that of the propose_agent call, or of the delegation it happens in.
	id        string
	delegated bool
	session.AgentDraft
}

func (l *draftLog) add(ctx context.Context, d session.AgentDraft) {
	p := proposedDraft{id: app.DelegationID(ctx), AgentDraft: d}
	p.delegated = p.id != ""
	if !p.delegated {
		p.id = core.ToolUseID(ctx)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.waiting = append(l.waiting, p)
}

// take removes and returns the drafts that are ready.
func (l *draftLog) take(ready func(proposedDraft) bool) (out []proposedDraft) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.waiting = slices.DeleteFunc(l.waiting, func(p proposedDraft) bool {
		if !ready(p) {
			return false
		}
		out = append(out, p)
		return true
	})
	return out
}

// keepDraft saves d with the conversation; one for the same file under the same
// call gives way to it.
func keepDraft(sess *session.Session, d proposedDraft) {
	if sess.Drafts == nil {
		sess.Drafts = map[string][]session.AgentDraft{}
	}
	old := slices.DeleteFunc(sess.Drafts[d.id], func(o session.AgentDraft) bool { return o.Path == d.Path })
	sess.Drafts[d.id] = append(old, d.AgentDraft)
}
