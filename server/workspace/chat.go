package workspace

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/config"
	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/journal"
	"github.com/Federicoand98/mani/server/wire"
	"github.com/Federicoand98/mani/session"
)

// Limits on what one message may carry.
const (
	maxImages     = 4
	maxImageBytes = 5 << 20
	defaultKeep   = 20
	minKeep       = 2
	maxKeep       = 500
)

var imageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// chats owns the conversations of the working directory and the replies being
// written. A reply runs on the server's context, not the connection's: closing
// the tab does not stop it, and it is saved when it ends (decision M2-4).
type chats struct {
	dir string // <workdir>/.mani/sessions

	once     sync.Once
	store    session.Store
	storeErr error

	mu    sync.Mutex
	turns map[string]*turn
	live  atomic.Int32 // turns, and messages whose agent is still starting: read without mu, held meanwhile

	ctx  context.Context // cancelled when mani web stops or changes folder
	stop context.CancelFunc
	wg   sync.WaitGroup

	// newRuntime builds the model-only runtime for a reply; tests swap it.
	newRuntime func(cfg config.Config, store session.Store, keep int) (*app.Runtime, error)
	// agent hands out the shared Runtime of a manifest (Server.acquireChatAgent).
	agent func(ctx context.Context, rel string) (*app.Runtime, func(), error)
	// assistant hands out the Runtime of the assistant on a model (Server.acquireAssistant).
	assistant func(ctx context.Context, st session.Store, provider, model string) (*app.Runtime, func(), error)

	// mentioned hands out the Runtime of an agent called for one message, and its
	// name (Server.acquireMentioned).
	mentioned func(ctx context.Context, st session.Store, rel string, sess *session.Session) (*app.Runtime, func(), string, error)

	// allowed holds "Allow for this conversation" answers, per conversation and
	// scope: one tool of one agent (M8.5-12). It lives as long as mani web: the
	// answer never changes the manifest (M3-8), and an edit that redefines the tool ends it.
	allowed map[string]map[string]bool

	// drafts are trial conversations with an agent not saved yet (M4-4).
	drafts map[string]*draft
}

type draft struct {
	rt    *app.Runtime
	store session.Store // in memory: nothing of a trial reaches the disk
	notes *trialNotes

	mu      sync.Mutex
	replies int // in progress: each still uses the Runtime and may write a note
	ended   bool
}

// hold keeps the trial usable by a reply until the returned func runs.
func (d *draft) hold() (release func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.replies++
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.replies--
		d.sweep()
	}
}

// close ends the trial, once no reply uses it.
func (d *draft) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ended = true
	d.sweep()
}

func (d *draft) sweep() {
	if d.ended && d.replies == 0 {
		d.rt.Close()
		d.notes.remove()
	}
}

type turn struct {
	agent   string // called for this message only (M8.5-14)
	cancel  context.CancelFunc
	mu      sync.Mutex
	subs    map[*subscriber]bool
	pending map[string]*ask // permission requests waiting for an answer
}

type ask struct {
	req   app.PermissionRequestPayload
	msg   wire.ServerMsg
	timer *time.Timer
}

// permissionTimeout matches mani serve: an unanswered request is denied.
var permissionTimeout = 10 * time.Minute

type subscriber struct {
	ctx context.Context
	ch  chan wire.ServerMsg
}

func newChats(workdir string) *chats {
	ctx, stop := context.WithCancel(context.Background())
	return &chats{
		dir:        filepath.Join(workdir, ".mani", "sessions"),
		turns:      map[string]*turn{},
		allowed:    map[string]map[string]bool{},
		drafts:     map[string]*draft{},
		ctx:        ctx,
		stop:       stop,
		newRuntime: modelRuntime,
	}
}

// modelRuntime is a runtime with no tools: in M2 the chat is the model alone.
func modelRuntime(cfg config.Config, store session.Store, keep int) (*app.Runtime, error) {
	rt := app.NewFromConfig(cfg).WithSessionStore(store)
	if err := rt.ClientErr(); err != nil {
		return nil, err
	}
	if err := app.RegisterContextManagement(rt, true, 2, 0); err != nil {
		return nil, err
	}
	return rt, nil
}

// sessions opens the store on first use. The folder gets its own .gitignore,
// so conversations stay out of a project's history without touching its files.
func (c *chats) sessions() (session.Store, error) {
	c.once.Do(func() {
		root := filepath.Dir(c.dir)
		if err := os.MkdirAll(c.dir, 0o755); err != nil {
			c.storeErr = fmt.Errorf("conversations: %w", err)
			return
		}
		ignore := filepath.Join(root, ".gitignore")
		if _, err := os.Stat(ignore); errors.Is(err, os.ErrNotExist) {
			_ = os.WriteFile(ignore, []byte("# written by mani web: conversations are not part of the project\n*\n"), 0o644)
		}
		c.store, c.storeErr = session.NewFileStore(c.dir)
	})
	return c.store, c.storeErr
}

// replying is how many replies are being written.
func (c *chats) replying() int { return int(c.live.Load()) }

var errFolderClosed = errors.New("mani moved to another folder, or is stopping: reload the page")

func (c *chats) running(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turns[id] != nil
}

// close stops the replies in progress; each one saves what it has.
func (c *chats) close() {
	c.stop()
	c.mu.Lock() // a reply being started either counts in wg by now, or is refused
	c.mu.Unlock()
	c.wg.Wait()
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, d := range c.drafts {
		d.close()
		delete(c.drafts, id)
	}
}

func (s *Server) handleListConversations(w http.ResponseWriter, r *http.Request) {
	st, err := s.chats.sessions()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	metas, err := st.List()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := ConversationList{Conversations: []ConversationMeta{}}
	for _, m := range metas {
		out.Conversations = append(out.Conversations, ConversationMeta{
			ID: m.ID, Title: m.Title, Provider: m.Provider, Model: m.Model, Agent: m.Agent,
			UpdatedAt: m.UpdatedAt.UTC().Format(time.RFC3339), Running: s.chats.running(m.ID),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateConversation(w http.ResponseWriter, r *http.Request) {
	var in ConversationInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad request body: "+err.Error())
		return
	}
	agent := ""
	if in.Agent != nil {
		agent = *in.Agent
	}
	if agent != "" && agent != assistantAgent {
		if _, err := s.resolve(agent, true); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else if msg := checkModel(in.Provider, in.Model); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	st, err := s.chats.sessions()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	sess := session.New(in.Model)
	sess.Provider = in.Provider
	sess.Agent = agent
	sess.Title = in.Title
	if err := st.Save(sess); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, s.chats.toDTO(sess))
}

// checkModel refuses a provider that is unknown or not added.
func checkModel(provider, model string) string {
	if provider == "" || model == "" {
		return "a conversation needs a provider and a model"
	}
	cfg, err := config.Load()
	if err != nil {
		return err.Error()
	}
	e, ok := lookup(provider, cfg)
	if !ok {
		return fmt.Sprintf("unknown provider %q", provider)
	}
	if !cfg.Providers[provider].Enabled {
		return e.label + " is not added: add it in Providers first"
	}
	return ""
}

// conversation loads {id} or answers 404.
func (s *Server) conversation(w http.ResponseWriter, r *http.Request) (*session.Session, session.Store, bool) {
	st, err := s.chats.sessions()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return nil, nil, false
	}
	sess, err := st.Load(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "no such conversation")
		return nil, nil, false
	}
	return sess, st, true
}

func (s *Server) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	sess, _, ok := s.conversation(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.chats.toDTO(sess))
}

func (s *Server) handlePatchConversation(w http.ResponseWriter, r *http.Request) {
	var in ConversationInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad request body: "+err.Error())
		return
	}
	sess, st, ok := s.conversation(w, r)
	if !ok {
		return
	}
	if s.chats.running(sess.ID) {
		writeError(w, http.StatusConflict, "the model is still answering in this conversation")
		return
	}
	if in.Provider != "" || in.Model != "" {
		p, m := pick(in.Provider, sess.Provider), pick(in.Model, sess.Model)
		if msg := checkModel(p, m); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
		sess.Provider, sess.Model = p, m
	}
	if in.Agent != nil {
		if *in.Agent == assistantAgent {
			if msg := checkModel(sess.Provider, sess.Model); msg != "" {
				writeError(w, http.StatusBadRequest, msg)
				return
			}
		} else if *in.Agent != "" {
			if _, err := s.resolve(*in.Agent, true); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
		} else if sess.Provider == "" || sess.Model == "" {
			writeError(w, http.StatusBadRequest, "pick a model before removing the agent")
			return
		}
		sess.Agent = *in.Agent
	}
	if in.Title != "" {
		sess.Title = in.Title
	}
	if err := st.Save(sess); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.chats.toDTO(sess))
}

func pick(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

func (s *Server) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	sess, st, ok := s.conversation(w, r)
	if !ok {
		return
	}
	if s.chats.running(sess.ID) {
		writeError(w, http.StatusConflict, "the model is still answering: stop it first")
		return
	}
	if err := st.Delete(sess.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *chats) toDTO(sess *session.Session) Conversation {
	out := Conversation{
		Context: sess.Context,
		ConversationMeta: ConversationMeta{
			ID: sess.ID, Title: sess.Title, Provider: sess.Provider, Model: sess.Model, Agent: sess.Agent,
			UpdatedAt: sess.UpdatedAt.UTC().Format(time.RFC3339), Running: c.running(sess.ID),
		},
		Messages: []ChatMessage{},
	}
	names := map[string]string{} // tool_use id → tool name, for the results
	for i, m := range sess.Memory().Messages() {
		if m.Role == core.RoleSystem {
			continue
		}
		msg := ChatMessage{Role: string(m.Role), Agent: sess.AnsweredBy[i], Parts: []ChatPart{}}
		for _, b := range m.Content {
			switch v := b.(type) {
			case core.TextBlock:
				msg.Parts = append(msg.Parts, ChatPart{Type: "text", Text: v.Text})
			case core.ImageBlock:
				msg.Parts = append(msg.Parts, ChatPart{Type: "image", MediaType: v.MediaType, Data: base64.StdEncoding.EncodeToString(v.Data)})
			case core.ToolUseBlock:
				names[v.ID] = v.Name
				in, _ := json.Marshal(v.Input)
				part := ChatPart{Type: "tool_call", Name: v.Name, Input: string(in)}
				if d, ok := sess.Delegations[v.ID]; ok && v.Name == "delegate" {
					part.Delegation = toDelegation(d)
				}
				for _, d := range sess.Drafts[v.ID] {
					part.Drafts = append(part.Drafts, AgentDraft(d))
				}
				msg.Parts = append(msg.Parts, part)
			case core.ToolResultBlock:
				msg.Parts = append(msg.Parts, ChatPart{Type: "tool_result", Name: names[v.ToolUseID], Text: v.Content, IsError: v.IsError})
			}
		}
		if len(msg.Parts) > 0 {
			out.Messages = append(out.Messages, msg)
		}
	}
	return out
}

func toDelegation(d session.Delegation) *Delegation {
	out := &Delegation{Agent: d.Agent, Task: d.Task, Status: string(d.Status),
		InputTokens: d.InputTokens, OutputTokens: d.OutputTokens, Tools: []DelegationTool{}}
	for _, t := range d.Tools {
		out.Tools = append(out.Tools, DelegationTool{Name: t.Name, Arg: t.Arg, Agent: t.Agent, Status: string(t.Status)})
	}
	return out
}

// handleChatSocket carries one conversation: input and cancel in, the reply out.
// The cookie was checked by s.api; websocket.Accept refuses an Origin that is
// not this host, which is what stops another site from opening it.
func (s *Server) handleChatSocket(w http.ResponseWriter, r *http.Request) {
	sess, st, ok := s.conversation(w, r)
	if !ok {
		return
	}
	s.serveSocket(w, r, sess, st)
}

// serveSocket runs the socket of one conversation, saved or a draft's.
func (s *Server) serveSocket(w http.ResponseWriter, r *http.Request, sess *session.Session, st session.Store) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(maxImages*maxImageBytes*4/3 + 1<<20) // base64 images plus the text

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// A closed folder drops its pages; it must not wait for one that stopped reading.
	defer context.AfterFunc(s.chats.ctx, cancel)()
	sub := &subscriber{ctx: ctx, ch: make(chan wire.ServerMsg, 64)}

	go func() { // the only writer on this connection
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-sub.ch:
				if err := wsjson.Write(ctx, conn, m); err != nil {
					cancel()
					return
				}
			}
		}
	}()

	s.chats.attach(sess.ID, sub) // a reply already running: tell the page

	for {
		var msg wire.ClientMsg
		if err := wsjson.Read(ctx, conn, &msg); err != nil {
			s.chats.detach(sess.ID, sub)
			return
		}
		switch msg.Type {
		case "input":
			if err := s.chats.start(sess.ID, st, msg, sub); err != nil {
				sub.send(wire.ErrorMsg(err.Error()))
			}
		case "cancel":
			s.chats.cancel(sess.ID)
		case "permission_response":
			s.chats.decide(sess.ID, msg.RequestID, msg.Decision)
		default:
			sub.send(wire.ErrorMsg(fmt.Sprintf("unknown message type %q", msg.Type)))
		}
	}
}

func (sub *subscriber) send(m wire.ServerMsg) {
	select {
	case sub.ch <- m:
	case <-sub.ctx.Done():
	}
}

func (c *chats) attach(id string, sub *subscriber) {
	c.mu.Lock()
	t := c.turns[id]
	c.mu.Unlock()
	if t == nil {
		return
	}
	t.mu.Lock()
	t.subs[sub] = true
	waiting := make([]wire.ServerMsg, 0, len(t.pending))
	for _, a := range t.pending {
		waiting = append(waiting, a.msg)
	}
	t.mu.Unlock()
	sub.send(wire.ServerMsg{Type: "busy", Payload: wire.Busy{Agent: t.agent}})
	for _, m := range waiting { // a reopened tab can still answer
		sub.send(m)
	}
}

func (c *chats) detach(id string, sub *subscriber) {
	c.mu.Lock()
	t := c.turns[id]
	c.mu.Unlock()
	if t != nil {
		t.mu.Lock()
		delete(t.subs, sub)
		t.mu.Unlock()
	}
}

func (c *chats) cancel(id string) {
	c.mu.Lock()
	t := c.turns[id]
	c.mu.Unlock()
	if t != nil {
		t.cancel()
	}
}

// start validates a message and begins the reply. It reloads the conversation
// from disk, so a model changed with PATCH since the page opened is honoured.
func (c *chats) start(id string, st session.Store, msg wire.ClientMsg, sub *subscriber) error {
	images, err := decodeImages(msg.Images)
	if err != nil {
		return err
	}
	if msg.Input == "" && len(images) == 0 {
		return errors.New("empty message")
	}
	keep := msg.Keep
	if keep == 0 {
		keep = defaultKeep
	}
	if keep < minKeep || keep > maxKeep {
		return fmt.Errorf("memory must be between %d and %d messages, got %d", minKeep, maxKeep, keep)
	}

	c.mu.Lock()
	if c.turns[id] != nil {
		c.mu.Unlock()
		return errors.New("the model is still answering: wait for it, or stop it")
	}
	sess, err := st.Load(id)
	if err != nil {
		c.mu.Unlock()
		return errors.New("no such conversation")
	}
	c.live.Add(1)
	rt, release, answeredBy, err := c.runtimeFor(sess, st, keep, msg.Agent)
	if err != nil {
		c.live.Add(-1)
		c.mu.Unlock()
		return err
	}
	if c.ctx.Err() != nil {
		c.live.Add(-1)
		c.mu.Unlock()
		release()
		return errFolderClosed
	}

	drafts := &draftLog{}
	ctx, cancel := context.WithCancel(context.WithValue(app.WithSource(c.ctx, "web"), draftLogKey{}, drafts))
	t := &turn{agent: answeredBy, cancel: cancel, subs: map[*subscriber]bool{sub: true}, pending: map[string]*ask{}}
	c.turns[id] = t
	c.wg.Add(1)
	c.mu.Unlock()

	attachments := make([]core.ContentBlock, len(images))
	for i, img := range images {
		attachments[i] = img
	}
	from := len(sess.Memory().Messages())
	events, _ := rt.ExecuteIn(ctx, sess, msg.Input, attachments...)

	go func() {
		defer c.wg.Done()
		defer cancel()
		defer release()
		var last wire.ServerMsg
		delegations := map[string]session.Delegation{}
		var proposed []proposedDraft
		showDrafts := func(ready func(proposedDraft) bool) {
			for _, d := range drafts.take(ready) {
				proposed = append(proposed, d)
				t.broadcast(wire.ServerMsg{Type: "agent_draft", Payload: wire.AgentDraft{
					ID: d.id, Name: d.Name, Path: d.Path, Text: d.Text, Summary: d.Summary, Assumptions: d.Assumptions,
				}})
			}
		}
		for ev := range events {
			if p, ok := ev.Payload.(app.DelegationPayload); ok {
				delegations[p.ID] = p.Delegation
			}
			if ev.Type == app.EventPermissionRequest {
				c.ask(id, t, ev.Payload.(app.PermissionRequestPayload))
				continue
			}
			if ev.Type == app.EventDone {
				if p, ok := ev.Payload.(app.DonePayload); ok && p.Result != nil {
					t.broadcast(wire.ServerMsg{Type: "structured", Payload: p.Result})
				}
			}
			if m, ok := wire.FromEvent(ev); ok {
				last = m
				if m.Type == "done" || m.Type == "error" || m.Type == "cancelled" {
					continue // sent once the conversation is saved
				}
				t.broadcast(m)
			}
			result, _ := ev.Payload.(app.ToolCallResultPayload)
			showDrafts(func(d proposedDraft) bool {
				_, started := delegations[d.id]
				return started || !d.delegated && result.Name == proposeAgent
			})
		}
		showDrafts(func(proposedDraft) bool { return true })
		// The run is over: nobody else touches the session.
		for _, d := range proposed {
			keepDraft(sess, d)
		}
		if len(delegations) > 0 {
			if sess.Delegations == nil {
				sess.Delegations = map[string]session.Delegation{}
			}
			maps.Copy(sess.Delegations, delegations)
		}
		if answeredBy != "" {
			if sess.AnsweredBy == nil {
				sess.AnsweredBy = map[int]string{}
			}
			for i := range sess.Memory().Messages()[from:] {
				sess.AnsweredBy[from+i] = answeredBy
			}
		}
		// ExecuteIn saves on success and on cancel, not on error: save always,
		// so the question survives a provider that refused to answer.
		if err := st.Save(sess); err != nil && last.Type != "error" {
			last = wire.ErrorMsg("the reply was not saved: " + err.Error())
		}
		c.mu.Lock()
		delete(c.turns, id)
		c.live.Add(-1)
		c.mu.Unlock()
		t.broadcast(last)
	}()
	return nil
}

// runtimeFor picks who answers: the agent called for this message, with its name,
// or the one of the conversation. Called with c.mu held.
func (c *chats) runtimeFor(sess *session.Session, st session.Store, keep int, mentioned string) (*app.Runtime, func(), string, error) {
	if d := c.drafts[sess.ID]; d != nil {
		return d.rt, d.hold(), "", nil
	}
	if mentioned != "" {
		return c.mentioned(c.ctx, st, mentioned, sess)
	}
	rt, release, err := c.usualRuntime(sess, st, keep)
	return rt, release, "", err
}

// usualRuntime is that of the assistant, of the conversation's agent (shared) or
// of the model alone (built for this reply).
func (c *chats) usualRuntime(sess *session.Session, st session.Store, keep int) (*app.Runtime, func(), error) {
	if sess.Agent == assistantAgent {
		return c.assistant(c.ctx, st, sess.Provider, sess.Model)
	}
	if sess.Agent != "" {
		rt, release, err := c.agent(c.ctx, sess.Agent)
		if err != nil {
			return nil, nil, err
		}
		return rt, release, nil
	}
	if msg := checkModel(sess.Provider, sess.Model); msg != "" {
		return nil, nil, errors.New(msg)
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, err
	}
	cfg.Provider = sess.Provider
	cfg.SetActiveModel(sess.Model)
	rt, err := c.newRuntime(cfg, st, keep)
	if err != nil {
		return nil, nil, err
	}
	return rt, func() {}, nil
}

// ask handles a permission request: answered at once when the tool was allowed
// to this agent for this conversation, otherwise shown to every tab of it until someone
// answers or it times out.
func (c *chats) ask(conv string, t *turn, p app.PermissionRequestPayload) {
	c.mu.Lock()
	ok := c.allowed[conv][p.Scope]
	c.mu.Unlock()
	if ok {
		go func() { p.Respond <- app.AllowRemembered }()
		return
	}
	reqID := RandomToken()[:16]
	msg := wire.ServerMsg{Type: "permission_request", Payload: wire.PermissionRequest{
		RequestID: reqID, Agent: p.Agent, Caller: p.Caller, ToolName: p.ToolName, RiskLevel: p.RiskLevel, Input: p.Input, Preview: p.Preview,
	}}
	a := &ask{req: p, msg: msg}
	t.mu.Lock()
	t.pending[reqID] = a
	t.mu.Unlock()
	a.timer = time.AfterFunc(permissionTimeout, func() { c.decide(conv, reqID, "expired") })
	t.broadcast(msg)
}

// decide answers a pending request. "allow_conversation" is remembered for the
// rest of this conversation; the Runtime, shared with other conversations,
// only ever hears "once" (decision M3-8).
func (c *chats) decide(conv, reqID, decision string) {
	c.mu.Lock()
	t := c.turns[conv]
	c.mu.Unlock()
	if t == nil {
		return
	}
	t.mu.Lock()
	a := t.pending[reqID]
	delete(t.pending, reqID)
	t.mu.Unlock()
	if a == nil {
		return // already answered, or timed out
	}
	a.timer.Stop()

	d, origin := app.Deny, journal.OriginWeb
	switch decision {
	case "allow_once":
		d = app.AllowOnce
	case "allow_conversation":
		d = app.AllowOnce
		c.mu.Lock()
		if c.allowed[conv] == nil {
			c.allowed[conv] = map[string]bool{}
		}
		c.allowed[conv][a.req.Scope] = true
		c.mu.Unlock()
	case "expired":
		d, origin = app.DenyExpired, journal.OriginTimeout
		decision = "deny"
	default:
		decision = "deny"
	}
	go a.req.Decide(d, origin)
	t.broadcast(wire.ServerMsg{Type: "permission_resolved", Payload: wire.PermissionResolved{RequestID: reqID, Decision: decision}})
}

func (t *turn) broadcast(m wire.ServerMsg) {
	t.mu.Lock()
	subs := make([]*subscriber, 0, len(t.subs))
	for s := range t.subs {
		subs = append(subs, s)
	}
	t.mu.Unlock()
	for _, s := range subs {
		s.send(m)
	}
}

func decodeImages(in []wire.Image) ([]core.ImageBlock, error) {
	if len(in) > maxImages {
		return nil, fmt.Errorf("at most %d images per message, got %d", maxImages, len(in))
	}
	out := make([]core.ImageBlock, 0, len(in))
	for i, img := range in {
		if !slices.Contains(imageTypes, img.MediaType) {
			return nil, fmt.Errorf("image %d: %q is not supported (png, jpeg, gif or webp)", i+1, img.MediaType)
		}
		data, err := base64.StdEncoding.DecodeString(img.Data)
		if err != nil {
			return nil, fmt.Errorf("image %d: not valid base64", i+1)
		}
		if len(data) > maxImageBytes {
			return nil, fmt.Errorf("image %d is %.1f MB: the limit is %d MB", i+1, float64(len(data))/(1<<20), maxImageBytes>>20)
		}
		out = append(out, core.ImageBlock{MediaType: img.MediaType, Data: data})
	}
	return out, nil
}
