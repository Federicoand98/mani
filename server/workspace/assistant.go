package workspace

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/session"
)

const (
	// assistantAgent is the Agent of a conversation the assistant answers. It is
	// not a path: resolve refuses a name without .yaml.
	assistantAgent = "assistant"
	// assistantFile, when it is a valid manifest, answers instead of the included one.
	assistantFile = "agents/assistant.yaml"
)

//go:embed assistant.yaml
var assistantYAML []byte

// includedAssistant is the manifest shipped in the binary, ready for this folder.
func (s *Server) includedAssistant() (manifest.Spec, error) {
	return s.included(assistantYAML, assistantAgent)
}

func (s *Server) included(text []byte, name string) (manifest.Spec, error) {
	spec, ps := manifest.Check(text, s.opt.Dir)
	if len(ps) > 0 {
		return spec, fmt.Errorf("the included %s: %s", name, ps[0].Message)
	}
	s.anchor(&spec)
	spec.File = name
	return spec, nil
}

// acquireAssistant returns the Runtime that answers a conversation of the
// assistant on the given model, and a release func for when the reply ends. The
// included one is built for each reply: it has no MCP server to connect, and its
// prompt describes the folder of that moment.
func (s *Server) acquireAssistant(ctx context.Context, st session.Store, provider, model string) (*app.Runtime, func(), error) {
	if spec, ok := s.assistantReplacement(); ok {
		if spec.Identity.Provider == "" && spec.Identity.Model == "" {
			if msg := checkModel(provider, model); msg != "" {
				return nil, nil, errors.New(msg)
			}
		} else {
			provider, model = "", "" // unused: every conversation shares one Runtime
		}
		return s.acquireChatAgent(ctx, assistantFile, provider, model)
	}

	if msg := checkModel(provider, model); msg != "" {
		return nil, nil, errors.New(msg)
	}
	spec, err := s.includedAssistant()
	if err != nil {
		return nil, nil, err
	}
	spec.Identity.Provider, spec.Identity.Model = provider, model
	agents, err := s.folderAgents()
	if err != nil {
		return nil, nil, err
	}
	spec.Identity.Prompt += s.describeFolder(agents)
	rt, err := buildAgent(ctx, spec, app.WithAgents(s.agentsInChat(agents)))
	if err != nil {
		return nil, nil, fmt.Errorf("the assistant cannot start: %w", err)
	}
	rt.WithSessionStore(conversationsOnly{st})
	return rt, rt.Close, nil
}

// acquireMentioned returns the Runtime of the agent at rel, called by the user for
// one message (M8.5-14), and the name it goes by. Nobody delegates to it, so only
// its own permissions hold.
func (s *Server) acquireMentioned(ctx context.Context, st session.Store, rel string, sess *session.Session) (*app.Runtime, func(), string, error) {
	if rel == agentBuilder {
		rt, release, err := s.acquireBuilder(ctx, st, sess)
		return rt, release, agentBuilder, err
	}
	provider, model := sess.Provider, sess.Model
	abs, err := s.resolve(rel, true)
	if err != nil {
		return nil, nil, "", err
	}
	agents, err := s.folderAgents()
	if err != nil {
		return nil, nil, "", err
	}
	name := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
	for _, a := range agents {
		if a.File == abs {
			name = a.Name
		}
	}
	var rt *app.Runtime
	var release func()
	if rel == assistantFile && provider != "" && model != "" { // a conversation of another agent may have no model
		rt, release, err = s.acquireAssistant(ctx, st, provider, model)
	} else {
		rt, release, err = s.acquireChatAgent(ctx, rel, "", "")
	}
	return rt, release, name, err
}

// handleGetAssistant gives the included assistant as the file that would replace
// it, for the console to save as agents/assistant.yaml.
func (s *Server) handleGetAssistant(w http.ResponseWriter, _ *http.Request) {
	yaml := strings.ReplaceAll(string(assistantYAML), "\r\n", "\n")
	_, text, _ := strings.Cut(yaml, "\n\n") // without the comment about the included one
	text = "# The assistant of this folder: it answers in the chat instead of the one included in mani.\n\n" + text
	writeJSON(w, http.StatusOK, AgentFile{Path: assistantFile, Text: text, Version: version([]byte(text)), Problems: []Problem{}})
}

// assistantReplacement is the user's own assistant. One with problems does not
// count: the included one keeps answering.
func (s *Server) assistantReplacement() (manifest.Spec, bool) {
	return s.validAgent(assistantFile)
}

// validAgent is the manifest at rel, when it has no problems.
func (s *Server) validAgent(rel string) (manifest.Spec, bool) {
	abs, err := s.resolve(rel, true)
	if err != nil {
		return manifest.Spec{}, false
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return manifest.Spec{}, false
	}
	spec, ps := manifest.CheckFile(data, abs)
	return spec, len(ps) == 0
}

// describeFolder is the part of the assistant's prompt that changes: the working
// folder and the agents delegate offers, one per line.
func (s *Server) describeFolder(agents []app.AgentRef) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\nWorking folder: %s\n", s.opt.Dir)
	if len(agents) == 0 {
		b.WriteString("This folder has no other agents yet.\n")
		return b.String()
	}
	b.WriteString("Agents of this folder:\n")
	for _, a := range agents {
		b.WriteString(strings.TrimSuffix(fmt.Sprintf("- %s: %s", a.Name, a.Description), ": ") + "\n")
	}
	return b.String()
}
