// Package workspace serves mani web: the browser console and the API behind it,
// for every agent of one working directory. It is a driving adapter, like
// server/, but where server/ exposes one manifest, this one owns a folder.
package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/Federicoand98/mani/app"
)

type Options struct {
	Dir string // the working directory, absolute
	// Home is ~/mani, which the folder menu always offers; "" without one. This
	// package never looks for it by itself, so a test cannot touch the real one.
	Home string
	// StartedIn is where mani web was started without --dir: agents left there
	// are worth a notice (M8.5-17).
	StartedIn string
	Version   string
	Assets    fs.FS // the built console; without index.html a placeholder page is served
	Token     string
	// PublicURL, from ParsePublicURL, is the only address that gets an answer;
	// "" means this machine only.
	PublicURL string
	// OnLogin is called when the token is spent, with the one that replaces it,
	// so the command can print a link for another browser.
	OnLogin func(next string)
}

// Server is mani web on one folder; Console changes which one is active.
type Server struct {
	*shared
	opt     Options
	built   bool
	chats   *chats
	agents  agentRuntimes
	daemons *daemonHost
}

// shared is what does not depend on the folder, and outlives a change of it.
type shared struct {
	auth    *sessions
	public  string     // Options.PublicURL
	mu      sync.Mutex // serialises writes to config.json, auth.json and the manifests
	device  deviceFlow
	signIns signIns

	active atomic.Pointer[Server] // the last one made: a sign-in may end after a change of folder

	folderMu   sync.Mutex
	pickFolder func(context.Context, string) (string, bool, error)
}

func newShared(opt Options) *shared {
	sh := &shared{auth: newSessions(opt.Token, opt.OnLogin), public: opt.PublicURL, pickFolder: desktopFolderPicker().pick}
	if sh.public != "" {
		sh.auth.secure = true
		sh.pickFolder = func(context.Context, string) (string, bool, error) {
			return "", false, fmt.Errorf("%w: the dialog would open on the computer running mani.", errFolderUnavailable)
		}
	}
	return sh
}

func New(opt Options) *Server { return newServer(opt, newShared(opt)) }

func newServer(opt Options, sh *shared) *Server {
	s := &Server{shared: sh, opt: opt, chats: newChats(opt.Dir)}
	sh.active.Store(s)
	s.chats.agent = func(ctx context.Context, rel string) (*app.Runtime, func(), error) {
		return s.acquireChatAgent(ctx, rel, "", "")
	}
	s.chats.assistant = s.acquireAssistant
	s.chats.mentioned = s.acquireMentioned
	s.daemons = newDaemonHost(s)
	if opt.Assets != nil {
		if fi, err := fs.Stat(opt.Assets, "index.html"); err == nil && !fi.IsDir() {
			s.built = true
		}
	}
	return s
}

// Handler is the whole server: API, login exchange and static files, behind the
// host check and the security headers.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	s.api(mux, "GET /api/health", s.handleHealth)
	s.api(mux, "GET /api/settings", s.handleGetSettings)
	s.api(mux, "PUT /api/settings", s.handlePutSettings)
	s.api(mux, "GET /api/providers", s.handleListProviders)
	s.api(mux, "PUT /api/providers/{name}", s.handlePutProvider)
	s.api(mux, "DELETE /api/providers/{name}", s.handleDeleteProvider)
	s.api(mux, "POST /api/providers/{name}/test", s.handleTestProvider)
	s.api(mux, "GET /api/providers/{name}/models", s.handleProviderModels)
	s.api(mux, "POST /api/providers/{name}/model-limits", s.handleModelLimits)
	s.api(mux, "POST /api/providers/copilot/device", s.handleDeviceStart)
	s.api(mux, "GET /api/providers/copilot/device", s.handleDeviceStatus)
	s.api(mux, "GET /api/conversations", s.handleListConversations)
	s.api(mux, "POST /api/conversations", s.handleCreateConversation)
	s.api(mux, "GET /api/conversations/{id}", s.handleGetConversation)
	s.api(mux, "PATCH /api/conversations/{id}", s.handlePatchConversation)
	s.api(mux, "DELETE /api/conversations/{id}", s.handleDeleteConversation)
	s.api(mux, "GET /api/conversations/{id}/ws", s.handleChatSocket)
	s.api(mux, "GET /api/agents", s.handleListAgents)
	s.api(mux, "GET /api/assistant", s.handleGetAssistant)
	s.api(mux, "GET /api/agents/file/{path...}", s.handleGetAgent)
	s.api(mux, "PUT /api/agents/file/{path...}", s.handlePutAgent)
	s.api(mux, "POST /api/agents/file/{path...}", s.handleCreateAgent)
	s.api(mux, "DELETE /api/agents/file/{path...}", s.handleDeleteAgent)
	s.api(mux, "POST /api/agents/check", s.handleCheckAgent)
	s.api(mux, "GET /api/notes/{agent}", s.handleListNotes)
	s.api(mux, "GET /api/notes/{agent}/{name}", s.handleGetNote)
	s.api(mux, "PUT /api/notes/{agent}/{name}", s.handlePutNote)
	s.api(mux, "DELETE /api/notes/{agent}/{name}", s.handleDeleteNote)
	s.api(mux, "POST /api/mcp/test", s.handleTestMCP)
	s.api(mux, "POST /api/mcp/connect", s.handleConnectMCP)
	s.api(mux, "GET /api/mcp/connect/{id}", s.handleConnectStatus)
	s.api(mux, "GET /api/secrets", s.handleListSecrets)
	s.api(mux, "PUT /api/secrets/{name}", s.handlePutSecret)
	s.api(mux, "DELETE /api/secrets/{name}", s.handleDeleteSecret)
	s.api(mux, "GET /api/folders", s.handleFolders)
	s.api(mux, "POST /api/folders/pick", s.handlePickFolder)
	s.api(mux, "GET /api/runs", s.handleListRuns)
	s.api(mux, "GET /api/runs/{id}", s.handleGetRun)
	s.api(mux, "GET /api/templates", s.handleTemplates)
	s.api(mux, "GET /api/schedules", s.handleListSchedules)
	s.api(mux, "POST /api/schedules/{agent}/pause", s.handlePauseSchedule(true))
	s.api(mux, "POST /api/schedules/{agent}/resume", s.handlePauseSchedule(false))
	s.api(mux, "POST /api/schedules/{agent}/{trigger}/run", s.handleRunSchedule)
	s.api(mux, "GET /api/approvals", s.handleListApprovals)
	s.api(mux, "POST /api/approvals/{id}", s.handleDecideApproval)
	s.api(mux, "POST /api/drafts", s.handleCreateDraft)
	s.api(mux, "GET /api/drafts/{id}/ws", s.handleDraftSocket)
	s.api(mux, "DELETE /api/drafts/{id}", s.handleDeleteDraft)
	s.api(mux, "/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such endpoint: "+r.Method+" "+r.URL.Path)
	})
	// Not behind s.api: the auth server's redirect carries no session cookie.
	mux.HandleFunc("GET /oauth/callback", s.handleOAuthCallback)
	mux.HandleFunc("/", s.handleStatic)

	return s.hostCheck(securityHeaders(mux))
}

// StartDaemons runs the trigger daemons of the folder's agents until Close.
func (s *Server) StartDaemons() { go s.daemons.run() }

// Close stops the daemons and the replies being written; each reply saves what
// it has. Nothing starts afterwards, even from a request already in progress.
func (s *Server) Close() {
	// First: a chat waiting for an MCP server holds the lock a daemon may need to
	// finish starting, and only its context ends that wait.
	s.chats.stop()
	s.daemons.stop()
	s.chats.close()
	s.agents.close()
}

// api registers an endpoint that needs a signed-in browser.
func (s *Server) api(mux *http.ServeMux, pattern string, h http.HandlerFunc) {
	mux.Handle(pattern, s.auth.require(s.sameOrigin(h)))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, Health{Version: s.opt.Version, Dir: s.opt.Dir})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("workspace: write response", "err", err)
	}
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, APIError{Error: msg})
}

// readJSON decodes a request body, refusing unknown fields so a typo in the
// client fails loudly instead of being ignored.
func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}
