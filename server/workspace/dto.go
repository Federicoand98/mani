package workspace

import "github.com/Federicoand98/mani/core"

// The JSON the console reads and writes. `go generate` turns these structs into
// web/src/lib/api/types.ts, so a field added here reaches the frontend typed.

//go:generate go run github.com/gzuidhof/tygo@v0.2.21 generate --config ../../tygo.yaml

// Health is what the console checks first: who is serving it, and on which folder.
type Health struct {
	Version string `json:"version"`
	Dir     string `json:"dir"`
}

// Settings holds runtime defaults editable from the console, not browser preferences.
type Settings struct {
	MaxOutputTokens int `json:"maxOutputTokens"`
}

// Provider is one model provider mani knows, added by the user or not.
type Provider struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Local   bool   `json:"local"`
	Auth    string `json:"auth"` // "none", "key" or "device"
	BaseURL string `json:"baseUrl"`
	Enabled bool   `json:"enabled"`
	KeyHint string `json:"keyHint,omitempty"` // last four characters of the saved key
	Model   string `json:"model,omitempty"`   // the default model for this provider
	// A custom endpoint: declared by the user, speaking the API in Type.
	Custom      bool                        `json:"custom"`
	Type        string                      `json:"type,omitempty"`   // "openai", "anthropic" or "ollama"
	Models      []string                    `json:"models,omitempty"` // declared models, when the endpoint does not list them
	ModelLimits map[string]core.ModelLimits `json:"modelLimits,omitempty" tstype:"{ [key: string]: ModelLimits }"`
}

type ProviderList struct {
	Providers []Provider `json:"providers"`
}

// ProviderInput adds or edits a provider. Empty fields keep what is saved.
type ProviderInput struct {
	BaseURL string `json:"baseUrl,omitempty"`
	Key     string `json:"key,omitempty"`
	Model   string `json:"model,omitempty"`
	// Custom endpoints only. Models replaces the declared list when present.
	Label       string                      `json:"label,omitempty"`
	Type        string                      `json:"type,omitempty"`
	Models      []string                    `json:"models,omitempty"`
	ModelLimits map[string]core.ModelLimits `json:"modelLimits,omitempty" tstype:"{ [key: string]: ModelLimits }"`
}

type ModelLimitsInput struct {
	Model string `json:"model"`
}

type ModelLimits struct {
	ContextWindow   int `json:"context_window,omitempty"`
	MaxInputTokens  int `json:"max_input_tokens,omitempty"`
	MaxOutputTokens int `json:"max_output_tokens,omitempty"`
}

type ContextUsage struct {
	EstimatedInput  int    `json:"estimated_input"`
	InputBudget     int    `json:"input_budget"`
	OutputLimit     int    `json:"output_limit"`
	ContextWindow   int    `json:"context_window"`
	MaxInputTokens  int    `json:"max_input_tokens"`
	MaxOutputTokens int    `json:"max_output_tokens"`
	LimitSource     string `json:"limit_source"`
	LastInput       *int   `json:"last_input,omitempty"`
	State           string `json:"state"`
	Compacted       bool   `json:"compacted"`
}

// TestResult reports a connection test. A provider that refuses is not a server
// error: OK is false and Error carries the provider's own words.
type TestResult struct {
	OK      bool     `json:"ok"`
	Models  []string `json:"models"`
	Error   string   `json:"error,omitempty"`
	Warning string   `json:"warning,omitempty"`
}

type ModelList struct {
	Models []string `json:"models"`
}

// DeviceStart is the code the user types at the verification URL.
type DeviceStart struct {
	UserCode        string `json:"userCode"`
	VerificationURI string `json:"verificationUri"`
	ExpiresIn       int    `json:"expiresIn"`
}

// DeviceStatus is polled by the console while the user authorizes.
type DeviceStatus struct {
	Status string `json:"status"` // "idle", "pending", "done" or "error"
	Error  string `json:"error,omitempty"`
}

// APIError is the body of every non-2xx answer under /api.
type APIError struct {
	Error string `json:"error"`
}

// ConversationMeta is one row of the conversation list.
type ConversationMeta struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	Agent     string `json:"agent"`     // the manifest answering, relative to the working folder; "assistant" = the assistant; empty = the model alone
	UpdatedAt string `json:"updatedAt"` // RFC 3339
	Running   bool   `json:"running"`   // a reply is being written right now
}

type ConversationList struct {
	Conversations []ConversationMeta `json:"conversations"`
}

// Conversation is a conversation with its messages, as the page shows them.
type Conversation struct {
	ConversationMeta `tstype:",extends"`
	Messages         []ChatMessage      `json:"messages"`
	Context          *core.ContextUsage `json:"context,omitempty" tstype:"ContextUsage"`
}

type ChatMessage struct {
	Role  string     `json:"role"`            // "user" or "assistant"
	Agent string     `json:"agent,omitempty"` // who answered this message only, called with @name; "" = whoever answers the conversation
	Parts []ChatPart `json:"parts"`
}

// ChatPart is one piece of a message: text, an image (base64), a tool call the
// assistant made (Input is its JSON) or the result that came back.
type ChatPart struct {
	Type      string `json:"type"` // "text", "image", "tool_call" or "tool_result"
	Text      string `json:"text,omitempty"`
	MediaType string `json:"mediaType,omitempty"`
	Data      string `json:"data,omitempty"`
	Name      string `json:"name,omitempty"`
	Input     string `json:"input,omitempty"`
	IsError   bool   `json:"isError,omitempty"`
	// Of a tool_call to delegate: what the called agent did. Its answer is the tool_result.
	Delegation *Delegation `json:"delegation,omitempty"`
	// Of a tool_call: the agents proposed in it, or in the work it delegated.
	Drafts []AgentDraft `json:"drafts,omitempty"`
}

// AgentDraft is wire.AgentDraft as saved with the conversation.
type AgentDraft struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Text        string   `json:"text"`
	Summary     string   `json:"summary"`
	Assumptions []string `json:"assumptions"`
}

// Delegation is wire.Delegation as saved with the conversation.
type Delegation struct {
	Agent        string           `json:"agent"`
	Task         string           `json:"task"`
	Status       string           `json:"status"`
	InputTokens  int              `json:"input_tokens"`
	OutputTokens int              `json:"output_tokens"`
	Tools        []DelegationTool `json:"tools"`
}

type DelegationTool struct {
	Name   string `json:"name"`
	Arg    string `json:"arg"`
	Agent  string `json:"agent,omitempty"`
	Status string `json:"status"`
}

// ConversationInput creates or edits a conversation. Empty fields keep what is
// saved; Agent set to "" removes the agent, and the model alone answers.
type ConversationInput struct {
	Title    string  `json:"title,omitempty"`
	Provider string  `json:"provider,omitempty"`
	Model    string  `json:"model,omitempty"`
	Agent    *string `json:"agent,omitempty"`
}

// AgentSummary is one row of the agent list.
type AgentSummary struct {
	Path        string   `json:"path"` // relative to the working directory, with forward slashes
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Provider    string   `json:"provider"`
	Model       string   `json:"model"`
	Tools       int      `json:"tools"`
	Triggers    []string `json:"triggers"` // "every 30m", "daily 07:00", "webhook /hook"
	Status      string   `json:"status"`   // "ok", "problems" or "invalid" (the YAML does not parse)
	Problems    int      `json:"problems"`
	UpdatedAt   string   `json:"updatedAt"`
	// Why the agent's Runtime did not start the last time this version of the
	// file was tried (an MCP server that does not answer, a provider), or "".
	StartError string `json:"startError"`
	// The start failed because a remote MCP server needs someone to sign in
	// from the console (M7-11): no run of this agent opens a browser.
	NeedsSignIn bool `json:"needsSignIn"`
	// What calls it from a chat, with @ or through delegate: the name, or the
	// path when another agent has the same name; "" for one with problems.
	Mention string `json:"mention"`
}

type AgentList struct {
	Agents []AgentSummary `json:"agents"`
}

// AgentFile is a manifest as the editor needs it: its text, the version that
// a save must match, and what is wrong with it.
type AgentFile struct {
	Path     string    `json:"path"`
	Text     string    `json:"text"`
	Version  string    `json:"version"`
	Problems []Problem `json:"problems"`
	// NotesPath is the folder its Notes have from its name, when they are on
	// and the manifest writes none.
	NotesPath string `json:"notesPath,omitempty"`
}

// Problem is a manifest problem with its line (0 when unknown).
type Problem struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Message string `json:"message"`
}

// AgentWrite saves a manifest. Version is the one the editor loaded: a file
// changed since then is refused, unless Force says to overwrite it.
type AgentWrite struct {
	Text    string `json:"text"`
	Version string `json:"version,omitempty"`
	Force   bool   `json:"force,omitempty"`
}

// CheckInput validates a text that is not saved yet. Path places it, so
// !include resolves next to the file.
type CheckInput struct {
	Text string `json:"text"`
	Path string `json:"path"`
}

type CheckResult struct {
	Problems []Problem `json:"problems"`
	// NotesSharedWith are the other agents of the folder that keep their Notes
	// in the same place as this text.
	NotesSharedWith []AgentRef `json:"notesSharedWith,omitempty"`
}

// NotesList is the Notes of a saved agent and the space they take. Folder is
// relative to the working directory, with forward slashes.
type NotesList struct {
	Enabled       bool   `json:"enabled"` // false = context.notes is off, and nothing else is set
	Folder        string `json:"folder"`
	Files         []Note `json:"files"`
	Bytes         int64  `json:"bytes"`
	MaxBytes      int64  `json:"maxBytes"`
	MaxFiles      int    `json:"maxFiles"`
	MaxFileBytes  int64  `json:"maxFileBytes"`
	MaxIndexBytes int64  `json:"maxIndexBytes"`
}

type Note struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// NoteFile is a note as the editor needs it, with the version a save must match.
type NoteFile struct {
	Name    string `json:"name"`
	Text    string `json:"text"`
	Version string `json:"version"`
}

// NoteWrite saves a note, like AgentWrite a manifest.
type NoteWrite struct {
	Text    string `json:"text"`
	Version string `json:"version,omitempty"`
	Force   bool   `json:"force,omitempty"`
}

// FolderList is the subfolders of one folder, for the workspace picker.
type FolderList struct {
	Path    string   `json:"path"`
	Folders []string `json:"folders"`
}

// ActiveFolder is the folder the console works on and what its menu offers
// (M8.5-7). Schedules and Replying say what stops when the folder changes.
type ActiveFolder struct {
	Path      string       `json:"path"`
	Home      string       `json:"home"`      // ~/mani, "" when this machine has no home directory
	Recent    []string     `json:"recent"`    // newest first, without Path and Home
	Schedules int          `json:"schedules"` // agents whose triggers are running
	Replying  int          `json:"replying"`  // replies being written
	Found     *FoundFolder `json:"found,omitempty"`
}

// FoundFolder is the folder mani was started from, when it already holds agents
// or conversations and is not the active one (M8.5-17).
type FoundFolder struct {
	Path          string `json:"path"`
	Agents        int    `json:"agents"`
	Conversations int    `json:"conversations"`
}

// OpenFolder changes the active folder; Path is absolute. With Check mani only
// says whether it would open, before the page gives up unsaved changes.
type OpenFolder struct {
	Path  string `json:"path"`
	Check bool   `json:"check,omitempty"`
}

// NativeFolderRequest optionally starts the OS dialog at a directory on this machine.
type NativeFolderRequest struct {
	Path string `json:"path,omitempty"`
}

// NativeFolderResult contains the absolute directory selected outside or inside the workspace.
type NativeFolderResult struct {
	Path      string `json:"path"`
	Cancelled bool   `json:"cancelled"`
}

// Template is a manifest to start a new agent from, shared with mani init.
type Template struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	About string `json:"about"`
	Text  string `json:"text"`
}

type TemplateList struct {
	Templates []Template `json:"templates"`
}

// DraftInput starts a trial of a manifest not saved yet. Folder is where it
// will be saved, relative to the working directory; Path is the file itself,
// when known, and wins over Folder.
type DraftInput struct {
	Text   string `json:"text"`
	Folder string `json:"folder,omitempty"`
	Path   string `json:"path,omitempty"`
}

// Draft is a trial conversation: open /api/drafts/{id}/ws to talk with it.
type Draft struct {
	ID string `json:"id"`
}

// Run is one row of the Runs page: a run of an agent of this folder, read from
// its journal. Agent is empty for runs recorded before mani wrote it.
type Run struct {
	ID        string     `json:"id"`
	Agent     string     `json:"agent"`
	AgentPath string     `json:"agentPath"` // the manifest of this folder it came from, when it is known
	Model     string     `json:"model"`     // "provider / model"
	Task      string     `json:"task"`
	Source    string     `json:"source"` // "web", "cli", "daily", "cron", "webhook", "server", "mcp", "flow", ...
	SessionID string     `json:"sessionId"`
	Title     string     `json:"title"`  // of the console conversation it belongs to, if any
	Status    string     `json:"status"` // "running", "ok", "error" or "cancelled"
	StartedAt string     `json:"startedAt"`
	EndedAt   string     `json:"endedAt"` // "" while it runs
	Summary   RunSummary `json:"summary"`
}

type RunSummary struct {
	LLMCalls  int `json:"llmCalls"`
	ToolCalls int `json:"toolCalls"`
	InTokens  int `json:"inTokens"`
	OutTokens int `json:"outTokens"`
	Blocked   int `json:"blocked"`
	Masked    int `json:"masked"`
	Errors    int `json:"errors"`
}

// AgentRef names an agent of this folder by its name and its manifest.
type AgentRef struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// RunList is a page of runs, newest first. Next is the cursor of the following
// page ("" when there is none); Unrecorded lists the agents that keep no journal.
type RunList struct {
	Runs       []Run      `json:"runs"`
	Next       string     `json:"next"`
	Unrecorded []AgentRef `json:"unrecorded"`
}

type RunLimits struct {
	MaxTokens     int    `json:"maxTokens"`
	MaxToolCalls  int    `json:"maxToolCalls"`
	MaxIterations int    `json:"maxIterations"`
	MaxDuration   string `json:"maxDuration"`
}

// RunEvent is one step of a run, as the journal recorded it.
type RunEvent struct {
	Seq   int            `json:"seq"`
	At    string         `json:"at"`
	Depth int            `json:"depth"` // 0 for the agent, 1 and more for its subagents
	Kind  string         `json:"kind"`  // "run_start", "llm_call", "llm_response", "tool_call", "tool_result", "permission", "guardrail", "run_end"
	Data  map[string]any `json:"data" tstype:"{ [key: string]: any }"`
}

// RunDetail is a whole run. Limits is null when the run did not record them;
// Conversation is the id of the console conversation it belongs to, if any.
type RunDetail struct {
	Run               `tstype:",extends"`
	Manifest          string         `json:"manifest"` // the file the runner read, as it named it
	Answer            string         `json:"answer"`
	Error             string         `json:"error"`
	Limits            *RunLimits     `json:"limits"`
	Result            map[string]any `json:"result" tstype:"{ [key: string]: any } | null"`
	Events            []RunEvent     `json:"events"`
	Conversation      string         `json:"conversation"`
	ConversationTitle string         `json:"conversationTitle"`
}

// ScheduleList is every agent of the folder with run.triggers (M6-5).
type ScheduleList struct {
	Schedules []Schedule `json:"schedules"`
}

// Schedule is one agent's trigger daemon in mani web.
type Schedule struct {
	Agent    string            `json:"agent"` // identity.name
	Path     string            `json:"path"`  // the manifest, relative to the folder
	State    string            `json:"state"` // "active", "paused", "locked" or "error"
	Error    string            `json:"error,omitempty"`
	Triggers []ScheduleTrigger `json:"triggers"`
	Queue    ScheduleQueue     `json:"queue"`
	LastRun  *Run              `json:"lastRun,omitempty"` // the newest run of the agent from a trigger or Run now

	// The daemon did not start because a remote MCP server needs someone to
	// sign in (M7-11); State stays "error" and it keeps retrying.
	NeedsSignIn bool `json:"needsSignIn"`
}

type ScheduleTrigger struct {
	ID    string `json:"id"`
	Type  string `json:"type"` // "every", "daily" or "webhook"
	Next  string `json:"next"` // "" for a webhook and without a running daemon
	Last  string `json:"last"`
	Error string `json:"error,omitempty"` // why a webhook is not listening
	// As the manifest declares the trigger (M6.5-10); the token never leaves the server.
	Every  string `json:"every,omitempty"`
	At     string `json:"at,omitempty"`
	Addr   string `json:"addr,omitempty"`
	Path   string `json:"path,omitempty"` // "/hook" by default for a webhook
	Prompt string `json:"prompt,omitempty"`
}

// ScheduleQueue: in memory without run.scheduler.path, durable with it (M6-7).
type ScheduleQueue struct {
	Durable bool        `json:"durable"`
	Path    string      `json:"path,omitempty"`  // as the manifest writes it
	Stats   *QueueStats `json:"stats,omitempty"` // only while the daemon runs
}

type QueueStats struct {
	Pending int `json:"pending"`
	Running int `json:"running"`
	Failed  int `json:"failed"`
}

// ApprovalList is every "ask" of the folder's daemons waiting for a Decision,
// oldest first (M6-2, M6-9).
type ApprovalList struct {
	Approvals []Approval `json:"approvals"`
}

type Approval struct {
	ID      string `json:"id"`
	Agent   string `json:"agent"` // identity.name, else the file name
	Path    string `json:"path"`  // the manifest, relative to the folder; "" when unknown
	RunID   string `json:"runId"`
	Acting  string `json:"acting,omitempty"` // who wants to use the tool, when Agent delegated the work
	Caller  string `json:"caller,omitempty"` // who called it; alone, for a subagent without a name
	Tool    string `json:"tool"`
	Risk    string `json:"risk"`
	Preview string `json:"preview"`
	Expires string `json:"expires"`
}

// ApprovalDecision is the body of POST /api/approvals/{id}: only for this
// call; widening the permissions is a policy edit (M6-9).
type ApprovalDecision struct {
	Decision string `json:"decision" tstype:"'allow' | 'deny'"`
}

// MCPTestInput asks to connect to one server of a manifest that may not be
// saved yet. Path places the text, so !include resolves next to the file.
type MCPTestInput struct {
	Text   string `json:"text"`
	Path   string `json:"path"`
	Server string `json:"server"`
}

// MCPTestResult is what the server offers: every tool, whatever `tools:` says,
// so the console can tick the ones to keep.
type MCPTestResult struct {
	OK        bool      `json:"ok"`
	Transport string    `json:"transport,omitempty"` // streamable, sse or stdio
	Tools     []MCPTool `json:"tools"`
	Error     string    `json:"error,omitempty"`
	// NeedsSignIn: the server wants an OAuth token mani does not have; the
	// console offers Connect (M7-11).
	NeedsSignIn bool `json:"needsSignIn,omitempty"`
}

// MCPConnectInput starts a sign-in to one server of a manifest text. ClientID
// and ClientSecret are the manual client, for an auth server without dynamic
// registration (M7-10); auth.json keeps them only once the sign-in succeeds.
type MCPConnectInput struct {
	Text         string `json:"text"`
	Path         string `json:"path"`
	Server       string `json:"server"`
	ClientID     string `json:"clientId,omitempty"`
	ClientSecret string `json:"clientSecret,omitempty"`
}

// MCPConnectResult is the page to sign in at, or NeedsClient when the console
// has to ask for a client_id first.
type MCPConnectResult struct {
	ID          string `json:"id,omitempty"`
	AuthURL     string `json:"authUrl,omitempty"`
	NeedsClient bool   `json:"needsClient"`
	Error       string `json:"error,omitempty"`
}

// MCPConnectStatus is how a sign-in started by POST /api/mcp/connect went.
type MCPConnectStatus struct {
	State string `json:"state" tstype:"'pending' | 'done' | 'error'"`
	Error string `json:"error,omitempty"`
}

type MCPTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Secret is a name in auth.json; its value never leaves the server. Env says
// the environment defines the name, so ${VAR} uses that instead.
type Secret struct {
	Name string `json:"name"`
	Env  bool   `json:"env"`
}

type SecretList struct {
	Secrets []Secret `json:"secrets"`
}

type SecretInput struct {
	Value string `json:"value"`
}
