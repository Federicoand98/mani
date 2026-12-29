// Package wire is the WebSocket protocol between mani and a client: the agent
// server (mani serve) and the browser console (mani web) speak it alike. Field
// names are part of the protocol; `go generate ./server/workspace/` turns these
// structs into TypeScript for the console.
package wire

import (
	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/core"
)

// ClientMsg is what a client sends.
type ClientMsg struct {
	Type      string  `json:"type"` // "input", "cancel" or "permission_response"
	Input     string  `json:"input,omitempty"`
	Images    []Image `json:"images,omitempty"`
	Keep      int     `json:"keep,omitempty"`  // messages the model remembers (mani web only)
	Agent     string  `json:"agent,omitempty"` // the manifest that answers this message only (mani web only)
	RequestID string  `json:"request_id,omitempty"`
	Decision  string  `json:"decision,omitempty"` // allow_once | allow_always | allow_conversation (mani web) | deny
}

// Image travels base64-encoded.
type Image struct {
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// ServerMsg is what mani sends. Type names the payload: token and thinking
// carry Token, tool_call ToolCall, tool_result ToolResult, usage Usage,
// permission_request PermissionRequest, delegation Delegation, agent_draft AgentDraft, error Error; done and cancelled
// carry none; busy carries Busy; structured carries the agent's JSON answer as is.
type ServerMsg struct {
	Type    string `json:"type"`
	Payload any    `json:"payload,omitempty"`
}

// Busy tells a tab just opened that a reply is being written (mani web).
type Busy struct {
	Agent string `json:"agent,omitempty"` // called for this message only; "" = whoever answers the conversation
}

type Token struct {
	Text string `json:"text"`
}

type ToolCall struct {
	Name  string         `json:"name"`
	Input map[string]any `json:"input"`
}

type ToolResult struct {
	Name    string `json:"name"`
	Result  string `json:"result"`
	IsError bool   `json:"is_error"`
}

// Delegation is a call to delegate as it stands now, sent again whenever it
// changes: a message replaces the one before with the same id.
type Delegation struct {
	ID           string           `json:"id"`
	Agent        string           `json:"agent"` // who was called; "" for a subagent without a name
	Task         string           `json:"task"`
	Status       string           `json:"status"` // running | done | error | cancelled
	InputTokens  int              `json:"input_tokens"`
	OutputTokens int              `json:"output_tokens"`
	Tools        []DelegationTool `json:"tools"`
	Answer       string           `json:"answer,omitempty"` // what the caller got back, once it did
}

// DelegationTool is a call made during a delegation, by the called agent or by
// one further down.
type DelegationTool struct {
	Name   string `json:"name"`
	Arg    string `json:"arg"`             // what it acts on, shortened
	Agent  string `json:"agent,omitempty"` // who used it, when it is not the called agent itself
	Status string `json:"status"`          // running | done | error | cancelled | blocked
}

// AgentDraft is an agent that agent-builder proposed, to check and save (mani web
// only). It replaces the one before with the same id and path.
type AgentDraft struct {
	ID          string   `json:"id"` // of the delegation it was made in, or of the proposal
	Name        string   `json:"name"`
	Path        string   `json:"path"` // where saving puts it, relative to the working folder
	Text        string   `json:"text"` // the manifest
	Summary     string   `json:"summary"`
	Assumptions []string `json:"assumptions"`
}

type Usage struct {
	Input  int `json:"input"`
	Output int `json:"output"`
}

type Context struct {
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

type PermissionRequest struct {
	RequestID string         `json:"request_id"`
	Agent     string         `json:"agent,omitempty"`  // who wants to use the tool; "" for a subagent without a name
	Caller    string         `json:"caller,omitempty"` // who delegated to it; "" when it is the agent of the run
	ToolName  string         `json:"tool_name"`
	RiskLevel string         `json:"risk_level"`
	Input     map[string]any `json:"input"`
	Preview   string         `json:"preview"`
}

// PermissionResolved tells every tab watching a conversation that a request
// was answered, so the others can close it (mani web).
type PermissionResolved struct {
	RequestID string `json:"request_id"`
	Decision  string `json:"decision"`
}

type Error struct {
	Message string `json:"message"`
}

// FromEvent turns a runtime event into its message. It reports false for a
// permission request, which needs an id and a reply channel, so the caller
// handles it.
func FromEvent(ev app.Event) (ServerMsg, bool) {
	switch ev.Type {
	case app.EventToken:
		p := ev.Payload.(app.TokenPayload)
		return ServerMsg{Type: "token", Payload: Token{Text: p.Text}}, true
	case app.EventThinking:
		p := ev.Payload.(app.TokenPayload)
		return ServerMsg{Type: "thinking", Payload: Token{Text: p.Text}}, true
	case app.EventToolCall:
		p := ev.Payload.(app.ToolCallPayload)
		return ServerMsg{Type: "tool_call", Payload: ToolCall{Name: p.Name, Input: p.Input}}, true
	case app.EventToolResult:
		p := ev.Payload.(app.ToolCallResultPayload)
		return ServerMsg{Type: "tool_result", Payload: ToolResult{Name: p.Name, Result: p.Result, IsError: p.IsError}}, true
	case app.EventDelegation:
		p := ev.Payload.(app.DelegationPayload)
		tools := make([]DelegationTool, len(p.Tools))
		for i, t := range p.Tools {
			tools[i] = DelegationTool{Name: t.Name, Arg: t.Arg, Agent: t.Agent, Status: string(t.Status)}
		}
		return ServerMsg{Type: "delegation", Payload: Delegation{
			ID: p.ID, Agent: p.Agent, Task: p.Task, Status: string(p.Status),
			InputTokens: p.InputTokens, OutputTokens: p.OutputTokens, Tools: tools, Answer: p.Answer,
		}}, true
	case app.EventUsage:
		p := ev.Payload.(app.UsagePayload)
		return ServerMsg{Type: "usage", Payload: Usage{Input: p.Input, Output: p.Output}}, true
	case app.EventContext:
		p := ev.Payload.(core.ContextUsage)
		return ServerMsg{Type: "context", Payload: Context{
			EstimatedInput: p.EstimatedInput, InputBudget: p.InputBudget, OutputLimit: p.OutputLimit,
			ContextWindow: p.ContextWindow, MaxInputTokens: p.MaxInputTokens, MaxOutputTokens: p.MaxOutputTokens,
			LimitSource: p.LimitSource, LastInput: p.LastInput, State: p.State, Compacted: p.Compacted,
		}}, true
	case app.EventDone:
		return ServerMsg{Type: "done"}, true
	case app.EventCancelled:
		return ServerMsg{Type: "cancelled"}, true
	case app.EventError:
		p, _ := ev.Payload.(app.ErrorPayload)
		msg := ""
		if p.Err != nil {
			msg = p.Err.Error()
		}
		return ErrorMsg(msg), true
	default:
		return ServerMsg{}, false
	}
}

func ErrorMsg(s string) ServerMsg {
	return ServerMsg{Type: "error", Payload: Error{Message: s}}
}

// ParseDecision maps a permission_response; anything unknown is a deny.
func ParseDecision(s string) app.Decision {
	switch s {
	case "allow_once":
		return app.AllowOnce
	case "allow_always":
		return app.AllowAlways
	case "expired": // the server's own timeout, never sent by a client
		return app.DenyExpired
	default:
		return app.Deny
	}
}
