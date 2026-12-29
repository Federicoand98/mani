package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/session"
	"github.com/Federicoand98/mani/tool/mcp"
)

// buildAgent is app.Build; tests swap it to count builds.
var buildAgent = app.Build

// agentRuntimes keeps one Runtime per manifest (decision M3-9): built on the
// first message, shared by every conversation with that agent, and replaced
// when the file or saved provider/runtime settings change. A replaced Runtime
// is closed (with its MCP servers) only once no reply is using it.
type agentRuntimes struct {
	mu sync.Mutex
	m  map[string]*agentRT
	// failed keeps the last build error of each manifest, by file version:
	// the Agents list shows it until that file changes or builds. Its own
	// lock: mu is held during a build, which can hang on an MCP server.
	fmu    sync.Mutex
	failed map[string]startFailure
	gen    int // bumped by invalidate: the daemons rebuild on the new settings
}

func (a *agentRuntimes) generation() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.gen
}

type startFailure struct {
	version, msg string
	signIn       bool // the error is mcp.ErrNeedsSignIn (M7-11)
}

// startError is the last build failure of the agent at rel, if its file is
// still the version that failed; the zero value otherwise.
func (a *agentRuntimes) startError(rel, v string) startFailure {
	a.fmu.Lock()
	defer a.fmu.Unlock()
	if f, ok := a.failed[rel]; ok && f.version == v {
		return f
	}
	return startFailure{}
}

func (a *agentRuntimes) setFailed(rel string, f *startFailure) {
	a.fmu.Lock()
	defer a.fmu.Unlock()
	if f == nil {
		delete(a.failed, rel)
		return
	}
	if a.failed == nil {
		a.failed = map[string]startFailure{}
	}
	a.failed[rel] = *f
}

type agentRT struct {
	rt      *app.Runtime
	version string
	refs    int
	stale   bool
}

// acquire returns the Runtime of the agent at rel and a release func to call
// when the reply ends. ctx bounds the MCP connections, so it is the server's.
func (s *Server) acquireAgent(ctx context.Context, rel string) (*app.Runtime, func(), error) {
	return s.acquireAgentOn(ctx, rel, "", "")
}

// acquireAgentOn is acquireAgent with the model for a manifest that names
// neither a provider nor a model. Another model is another version: the Runtime
// is built again.
func (s *Server) acquireAgentOn(ctx context.Context, rel, provider, model string) (*app.Runtime, func(), error) {
	abs, err := s.resolve(rel, true)
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(abs)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, fmt.Errorf("the agent %s does not exist any more: remove it from this conversation, or pick another", rel)
	} else if err != nil {
		return nil, nil, err
	}
	v := version(data)
	built := v + "\x00" + provider + "\x00" + model

	a := &s.agents
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.m == nil {
		a.m = map[string]*agentRT{}
	}
	if e := a.m[rel]; e != nil {
		if e.version == built {
			e.refs++
			return e.rt, a.releaser(e), nil
		}
		e.stale = true
		if e.refs == 0 {
			e.rt.Close()
		}
		delete(a.m, rel)
	}

	spec, problems := manifest.CheckFile(data, abs)
	if len(problems) > 0 {
		return nil, nil, fmt.Errorf("the agent %s has %d problem(s), first: %s; fix it in the editor", rel, len(problems), problems[0].Message)
	}
	if spec.Identity.Provider == "" && spec.Identity.Model == "" {
		spec.Identity.Provider, spec.Identity.Model = provider, model
	}
	s.anchor(&spec)
	spec.File = rel // the runs of this agent say which file it was
	rt, err := buildAgent(ctx, spec, app.WithAgents(calledAgents{s}))
	if err != nil {
		err = fmt.Errorf("the agent %s cannot start: %w", rel, err)
		if ctx.Err() == nil { // not a console or daemon shutting down
			a.setFailed(rel, &startFailure{v, err.Error(), errors.Is(err, mcp.ErrNeedsSignIn)})
		}
		return nil, nil, err
	}
	a.setFailed(rel, nil)
	// Conversations with an agent are saved with the others, in the folder.
	if st, err := s.chats.sessions(); err == nil {
		rt.WithSessionStore(conversationsOnly{st})
	}
	e := &agentRT{rt: rt, version: built, refs: 1}
	a.m[rel] = e
	return rt, a.releaser(e), nil
}

// conversationsOnly saves only the sessions of a conversation, which name the
// agent. The runs of its triggers (sessions without one) are not kept, as in
// mani run: the journal records them, and they are not chats.
type conversationsOnly struct{ session.Store }

func (c conversationsOnly) Save(sess *session.Session) error {
	if sess.Agent == "" {
		return nil
	}
	return c.Store.Save(sess)
}

func (a *agentRuntimes) releaser(e *agentRT) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			e.refs--
			if e.stale && e.refs == 0 {
				e.rt.Close()
			}
		})
	}
}

func (a *agentRuntimes) invalidate() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gen++
	a.fmu.Lock()
	clear(a.failed)
	a.fmu.Unlock()
	for rel, e := range a.m {
		e.stale = true
		if e.refs == 0 {
			e.rt.Close()
		}
		delete(a.m, rel)
	}
}

func (a *agentRuntimes) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, e := range a.m {
		e.rt.Close()
		delete(a.m, k)
	}
}

// calledAgents loads the agents another one delegates to, ready to run in the
// working folder like the ones opened directly.
type calledAgents struct{ s *Server }

func (calledAgents) Agents() []app.AgentRef { return nil }

func (c calledAgents) Load(file string) (manifest.Spec, error) {
	spec, err := manifest.Load(file)
	if err != nil {
		return spec, err
	}
	c.s.anchor(&spec)
	return spec, nil
}

// anchor makes the relative paths of a manifest count from the working folder,
// as if mani run had been started there (decision M3-7).
func (s *Server) anchor(spec *manifest.Spec) {
	at := func(p string) string {
		if p == "" || filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(s.opt.Dir, p)
	}
	if spec.Capabilities.Workspace == "" {
		spec.Capabilities.Workspace = s.opt.Dir
	} else {
		spec.Capabilities.Workspace = at(spec.Capabilities.Workspace)
	}
	spec.Observability.Journal.Path = at(spec.Observability.Journal.Path)
	spec.Run.Scheduler.Path = at(spec.Run.Scheduler.Path)
}
