// Package session holds a conversation and its persistence.
//
// A Session bundles a Memory, a Plan and metadata (id, title, timestamps, model).
// Store is the persistence port, with in-memory and on-disk adapters; serialization
// of messages lives entirely in the adapter, so core stays unaware of it.
package session

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"github.com/Federicoand98/mani/core"
)

type StepStatus string

const (
	StepPending    StepStatus = "pending"
	StepInProgress StepStatus = "in_progress"
	StepDone       StepStatus = "done"
)

type PlanStep struct {
	Description string     `json:"description"`
	Status      StepStatus `json:"status"`
}

type Session struct {
	ID         string
	Title      string
	Model      string
	Provider   string // empty in sessions written before it existed
	Agent      string // the manifest answering, relative to the working folder; empty = the model alone
	Plan       []PlanStep
	CreatedAt  time.Time
	UpdatedAt  time.Time
	Compaction *CompactionCheckpoint
	Context    *core.ContextUsage
	// Delegations is what the called agents did, by the id of the delegate call.
	Delegations map[string]Delegation
	// AnsweredBy names the agent that answered one message only (an @name in the
	// console), by the index of the message in Memory.
	AnsweredBy map[int]string
	// Drafts are the agents proposed in the conversation, by the id of the call
	// they came from: the proposal, or the delegate call it happened in.
	Drafts map[string][]AgentDraft
	memory core.Memory
}

// DelegationStatus is how a delegation, or one tool used in it, is going.
type DelegationStatus string

const (
	DelegationRunning   DelegationStatus = "running"
	DelegationDone      DelegationStatus = "done"
	DelegationError     DelegationStatus = "error"
	DelegationCancelled DelegationStatus = "cancelled"
	DelegationBlocked   DelegationStatus = "blocked" // tools only: denied before running
)

// Delegation is one call to delegate made by the agent of the run, with all the
// work below it. What the called agent answered is the result of the call, in Memory.
type Delegation struct {
	Agent        string           `json:"agent"` // "" for a subagent without a name
	Task         string           `json:"task"`
	Status       DelegationStatus `json:"status"`
	InputTokens  int              `json:"input_tokens"`
	OutputTokens int              `json:"output_tokens"`
	Tools        []DelegationTool `json:"tools"`
}

type DelegationTool struct {
	Name   string           `json:"name"`
	Arg    string           `json:"arg"`             // what it acts on, shortened
	Agent  string           `json:"agent,omitempty"` // who used it, when it is not the called agent itself
	Status DelegationStatus `json:"status"`
}

// AgentDraft is the manifest of a new agent, proposed and not saved.
type AgentDraft struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"` // where saving puts it, relative to the working folder
	Text        string   `json:"text"`
	Summary     string   `json:"summary"`
	Assumptions []string `json:"assumptions"`
}

type CompactionCheckpoint struct {
	Summary         string `json:"summary"`
	CoveredMessages int    `json:"covered_messages"`
}

func New(model string) *Session {
	now := time.Now()

	return &Session{
		ID:        newID(),
		Model:     model,
		CreatedAt: now,
		UpdatedAt: now,
		memory:    core.NewInMemory(),
	}

}

func NewWithMemory(model string, memory core.Memory) *Session {
	s := New(model)
	s.memory = memory
	return s
}

func (s *Session) Memory() core.Memory { return s.memory }

func (s *Session) touch() {
	s.UpdatedAt = time.Now()
	// A session saved before its first message gets the placeholder; keep
	// deriving until a user message gives it a real title.
	if s.Title == "" || s.Title == noTitle {
		s.Title = deriveTitle(s.memory.Messages())
	}
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func deriveTitle(msgs []core.Message) string {
	for _, m := range msgs {
		if m.Role != core.RoleUser {
			continue
		}

		for _, b := range m.Content {
			if t, ok := b.(core.TextBlock); ok {
				title := strings.TrimSpace(t.Text)
				if len(title) > 50 {
					title = title[:50] + "..."
				}
				return title
			}
		}
	}

	return noTitle
}

const noTitle = "(no title)"
