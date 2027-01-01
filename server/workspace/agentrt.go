package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/session"
	"github.com/Federicoand98/mani/tool"
	"github.com/Federicoand98/mani/tool/mcp"
)

// buildAgent is app.Build; tests swap it to count builds.
var buildAgent = app.Build

// agentRuntimes keeps one Runtime per manifest (decision M3-9): built on the
// first message, shared by every conversation with that agent, and replaced
// when the file or saved provider/runtime settings change. A replaced Runtime
// is closed (with its MCP servers) only once no reply is using it.
// An agent with delegate has a second one for chats, which offers the agents of
// the folder: its triggers must not see them (M8.5-4).
type agentRuntimes struct {
	mu sync.Mutex
	m  map[string]*agentRT // by manifest path, plus inChat for the second one
	// closed: the folder is not active any more, and nobody would close a new Runtime.
	closed bool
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
	rt    *app.Runtime
	file  string // version of the manifest
	built string // the rest it was built from: model and offered agents
	refs  int
	stale bool
}

// inChat ends the key of a Runtime that offers the agents of the folder.
const inChat = "\x00chat"

// acquireAgent returns the Runtime of the agent at rel for an unattended run and
// a release func to call when it ends: delegate offers only the agents of the
// manifest. ctx bounds the MCP connections, so it is the server's.
func (s *Server) acquireAgent(ctx context.Context, rel string) (*app.Runtime, func(), error) {
	return s.acquireRuntime(ctx, rel, "", "", false)
}

// acquireChatAgent is acquireAgent for a reply in a chat: delegate also offers
// the agents of the folder. provider and model are for a manifest that names
// neither. Another model, or another list of agents, builds the Runtime again.
func (s *Server) acquireChatAgent(ctx context.Context, rel, provider, model string) (*app.Runtime, func(), error) {
	return s.acquireRuntime(ctx, rel, provider, model, true)
}

func (s *Server) acquireRuntime(ctx context.Context, rel, provider, model string, chat bool) (*app.Runtime, func(), error) {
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
	spec, problems := manifest.CheckFile(data, abs)
	key, built := rel, provider+"\x00"+model
	source := calledAgents{s: s}
	var offered []app.AgentRef
	if chat && delegates(spec) {
		if offered, err = s.folderAgents(); err != nil {
			return nil, nil, err
		}
		key += inChat
		built += fmt.Sprintf("\x00%q", offered)
	}

	a := &s.agents
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil, nil, errFolderClosed
	}
	if a.m == nil {
		a.m = map[string]*agentRT{}
	}
	// With an !include or a ${VAR} gone the Spec is empty and says nothing of delegate.
	if e := a.m[rel+inChat]; chat && len(problems) > 0 && e != nil && e.file == v {
		key = rel + inChat
	}
	for _, k := range []string{rel, rel + inChat} {
		e := a.m[k]
		// Problems in a file that built before come from outside it, such as an
		// agent it cites: the Runtime stays.
		if e == nil || e.file == v && (k != key || e.built == built || len(problems) > 0) {
			continue
		}
		e.stale = true
		if e.refs == 0 {
			e.rt.Close()
		}
		delete(a.m, k)
	}
	if e := a.m[key]; e != nil {
		e.refs++
		return e.rt, a.releaser(e), nil
	}

	if len(problems) > 0 {
		return nil, nil, fmt.Errorf("the agent %s has %d problem(s), first: %s; fix it in the editor", rel, len(problems), problems[0].Message)
	}
	if spec.Identity.Provider == "" && spec.Identity.Model == "" {
		spec.Identity.Provider, spec.Identity.Model = provider, model
	}
	if chat && delegates(spec) {
		source = s.agentsInChat(offered)
	}
	s.anchor(&spec)
	spec.File = rel // the runs of this agent say which file it was
	rt, err := buildAgent(ctx, spec, app.WithAgents(source))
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
	e := &agentRT{rt: rt, file: v, built: built, refs: 1}
	a.m[key] = e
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
	for k, e := range a.m {
		e.stale = true
		if e.refs == 0 {
			e.rt.Close()
		}
		delete(a.m, k)
	}
}

func (a *agentRuntimes) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	for k, e := range a.m {
		e.rt.Close()
		delete(a.m, k)
	}
}

// calledAgents loads the agents another one delegates to, ready to run in the
// working folder like the ones opened directly. The agents it calls are offered
// the same list: the folder's in a chat, nil in an unattended run (M8.5-4).
type calledAgents struct {
	s       *Server
	offered []app.AgentRef
	trial   *trialNotes // nil unless a trial calls them
}

// agentsInChat offers the agents of the folder, and agent-builder.
func (s *Server) agentsInChat(folder []app.AgentRef) calledAgents {
	c := calledAgents{s: s, offered: slices.Clone(folder)}
	about := ""
	if b, err := s.included(agentBuilderYAML, agentBuilder); err == nil {
		about = b.Identity.Description
	}
	c.offered = append(c.offered, app.AgentRef{Name: agentBuilder, Description: about, File: agentBuilder})
	return c
}

func (c calledAgents) Agents() []app.AgentRef { return c.offered }

// LoadFor is Load, and gives agent-builder the model of its caller and the tool
// that no manifest can declare.
func (c calledAgents) LoadFor(caller *app.Runtime, file string) (manifest.Spec, []tool.Tool, error) {
	if file == agentBuilder {
		spec, err := c.s.includedBuilder(caller.Provider(), caller.ModelName(), true)
		return spec, []tool.Tool{c.s.proposeTool()}, err
	}
	spec, err := c.Load(file)
	return spec, nil, err
}

func (c calledAgents) Load(file string) (manifest.Spec, error) {
	spec, err := manifest.Load(file)
	if err != nil {
		return spec, err
	}
	c.s.anchor(&spec)
	if c.trial != nil {
		err = c.trial.use(&spec)
	}
	return spec, err
}

// delegates reports whether the agent can call others.
func delegates(spec manifest.Spec) bool {
	return slices.ContainsFunc(spec.Capabilities.Tools, func(t manifest.ToolRef) bool {
		return t.Name == "delegate" && !t.IsSubprocess()
	})
}

// folderAgents are the valid agents of the folder, in path order, each under a
// name of its own: when identity.name is taken, the path tells them apart.
// ponytail: it walks the folder at every message of an agent that delegates, as
// the Agents list does; cache it if large folders make replies start late.
func (s *Server) folderAgents() ([]app.AgentRef, error) {
	type found struct {
		AgentSummary
		abs string
	}
	var valid []found
	err := s.eachManifest(func(rel, abs string, data []byte, mod time.Time) {
		if a := summarize(rel, data, abs, mod); a.Status == "ok" {
			valid = append(valid, found{a, abs})
		}
	})
	// The order of the Agents list, which is not the one of the walk.
	slices.SortFunc(valid, func(a, b found) int { return strings.Compare(a.Path, b.Path) })

	summaries := make([]AgentSummary, len(valid))
	for i, a := range valid {
		summaries[i] = a.AgentSummary
	}
	names := callNames(summaries)
	var out []app.AgentRef
	for _, a := range valid {
		if name, ok := names[a.Path]; ok {
			out = append(out, app.AgentRef{Name: name, Description: oneLine(a.Description), File: a.abs})
		}
	}
	return out, err
}

// callNames gives each valid agent, by path, the name that calls it. agents are
// in path order: the first with an identity.name keeps it, the path tells the
// others apart. The name of agent-builder is taken.
func callNames(agents []AgentSummary) map[string]string {
	out, taken := map[string]string{}, map[string]bool{}
	for _, a := range agents {
		if a.Status != "ok" {
			continue
		}
		for _, name := range []string{oneLine(a.Name), strings.TrimSuffix(a.Path, path.Ext(a.Path)), a.Path} {
			if !taken[name] && !strings.EqualFold(name, agentBuilder) {
				taken[name] = true
				out[a.Path] = name
				break
			}
		}
	}
	return out
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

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
	if spec.Context.Notes.Enabled {
		spec.Context.Notes.Path = at(spec.NotesPath())
	}
}
