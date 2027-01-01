package app

import "github.com/Federicoand98/mani/session"

type EventType string

const (
	EventToken             EventType = "token"
	EventThinking          EventType = "thinking"
	EventToolCall          EventType = "tool_call"
	EventToolResult        EventType = "tool_result"
	EventPermissionRequest EventType = "permission_request"
	EventDone              EventType = "done"
	EventError             EventType = "error"
	EventCancelled         EventType = "cancelled"
	EventUsage             EventType = "usage"
	EventContext           EventType = "context"
	EventDelegation        EventType = "delegation"
)

type Event struct {
	Type    EventType
	Payload any
}

type TokenPayload struct {
	Text string
}

type ToolCallPayload struct {
	Name  string
	Input map[string]any
}

type ToolCallResultPayload struct {
	Name    string
	Result  string
	IsError bool
}

type ErrorPayload struct {
	RunID string
	Err   error
}

type PermissionRequestPayload struct {
	RunID string
	// Agent is who wants to use the tool and Caller who delegated to it: ""
	// when it is the agent of the run. A subagent without a name has only a Caller.
	Agent  string
	Caller string
	// Scope is what a remembered answer covers: this tool, with the definition and
	// the workspace it has now, for this agent. A client that remembers one keeps it for Scope, since two
	// agents may share a name and a manifest may change between delegations.
	Scope     string
	ToolName  string
	RiskLevel string
	Input     map[string]any
	Respond   chan Decision
	Preview   string
	depth     int
	origin    *string // set by Decide, read after Respond delivers
}

// Decide sends d on Respond and tells the journal where it came from
// (journal.Origin*). A plain send on Respond records no origin.
func (p PermissionRequestPayload) Decide(d Decision, origin string) {
	if p.origin != nil {
		*p.origin = origin
	}
	p.Respond <- d
}

type UsagePayload struct {
	Input  int
	Output int
}

// DelegationPayload is a delegation of the agent of the run as it stands now:
// each one replaces the one before with the same ID, that of the delegate call.
type DelegationPayload struct {
	ID string
	session.Delegation
	Answer string // what the caller's model got back, once it did
}

type DonePayload struct {
	RunID  string
	Result map[string]any
	Text   string
}
