package workspace

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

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
		return s.acquireAgentOn(ctx, assistantFile, provider, model)
	}

	if msg := checkModel(provider, model); msg != "" {
		return nil, nil, errors.New(msg)
	}
	spec, err := s.includedAssistant()
	if err != nil {
		return nil, nil, err
	}
	spec.Identity.Provider, spec.Identity.Model = provider, model
	folder, err := s.describeFolder()
	if err != nil {
		return nil, nil, err
	}
	spec.Identity.Prompt += folder
	rt, err := buildAgent(ctx, spec, app.WithAgents(calledAgents{s}))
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
// folder and its valid agents, one per line.
// ponytail: it walks the folder at every message, as the Agents list does; cache
// the list if large folders make replies start late.
func (s *Server) describeFolder() (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "\nWorking folder: %s\n", s.opt.Dir)
	var agents []string
	err := s.eachManifest(func(rel, abs string, data []byte, mod time.Time) {
		if a := summarize(rel, data, abs, mod); a.Status == "ok" && rel != assistantFile {
			agents = append(agents, strings.TrimSuffix(fmt.Sprintf("- %s: %s", oneLine(a.Name), oneLine(a.Description)), ": "))
		}
	})
	if err != nil {
		return "", err
	}
	if len(agents) == 0 {
		b.WriteString("This folder has no other agents yet.\n")
	} else {
		b.WriteString("Agents of this folder:\n" + strings.Join(agents, "\n") + "\n")
	}
	return b.String(), nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
