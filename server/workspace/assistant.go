package workspace

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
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
	spec, ps := manifest.Check(assistantYAML, s.opt.Dir)
	if len(ps) > 0 {
		return spec, fmt.Errorf("the included assistant: %s", ps[0].Message)
	}
	s.anchor(&spec)
	spec.File = assistantAgent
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
	rt, err := buildAgent(ctx, spec, app.WithAgents(calledAgents{s, agents}))
	if err != nil {
		return nil, nil, fmt.Errorf("the assistant cannot start: %w", err)
	}
	rt.WithSessionStore(conversationsOnly{st})
	return rt, rt.Close, nil
}

// assistantReplacement is the user's own assistant. One with problems does not
// count: the included one keeps answering.
func (s *Server) assistantReplacement() (manifest.Spec, bool) {
	abs, err := s.resolve(assistantFile, true)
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
