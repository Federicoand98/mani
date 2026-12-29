package session

import (
	"encoding/base64"
	"time"

	"github.com/Federicoand98/mani/core"
)

// unico posto che conosce il formato json dei messaggi

type sessionDTO struct {
	ID         string                `json:"id"`
	Title      string                `json:"title"`
	Model      string                `json:"model"`
	Provider   string                `json:"provider,omitempty"`
	Agent      string                `json:"agent,omitempty"`
	Plan       []PlanStep            `json:"plan,omitempty"`
	CreatedAt  time.Time             `json:"created_at"`
	UpdatedAt  time.Time             `json:"updated_at"`
	Messages   []messageDTO          `json:"messages"`
	Compaction *CompactionCheckpoint `json:"compaction,omitempty"`
	Context    *core.ContextUsage    `json:"context,omitempty"`

	Delegations map[string]Delegation   `json:"delegations,omitempty"`
	AnsweredBy  map[int]string          `json:"answered_by,omitempty"`
	Drafts      map[string][]AgentDraft `json:"drafts,omitempty"`
}

type messageDTO struct {
	Role    string     `json:"role"`
	Content []blockDTO `json:"content"`
}

// è volutamente piatto -> tiene i campi di tutti i tipi di plocco con un discrimatore. Omitempty tiene il blocco pulito
type blockDTO struct {
	Type      string         `json:"type"` // "text" | "tool_use" | "tool_result" | "image"
	Text      string         `json:"text,omitempty"`
	ID        string         `json:"id,omitempty"`
	Name      string         `json:"name,omitempty"`
	MediaType string         `json:"media_type,omitempty"`
	Data      string         `json:"data,omitempty"`
	Input     map[string]any `json:"input,omitempty"`
	ToolUseID string         `json:"tool_use_id,omitempty"`
	Content   string         `json:"content,omitempty"`
	IsError   bool           `json:"is_error,omitempty"`
}

// ---- core -> DTO (scrittura)

func toSessionDTO(s *Session) sessionDTO {
	msgs := s.memory.Messages()
	out := make([]messageDTO, len(msgs))

	for i, m := range msgs {
		out[i] = toMessageDTO(m)
	}

	return sessionDTO{
		ID:         s.ID,
		Title:      s.Title,
		Model:      s.Model,
		Provider:   s.Provider,
		Agent:      s.Agent,
		Plan:       s.Plan,
		CreatedAt:  s.CreatedAt,
		UpdatedAt:  s.UpdatedAt,
		Messages:   out,
		Compaction: s.Compaction,
		Context:    s.Context,

		Delegations: s.Delegations,
		AnsweredBy:  s.AnsweredBy,
		Drafts:      s.Drafts,
	}
}

func toMessageDTO(m core.Message) messageDTO {
	blocks := make([]blockDTO, len(m.Content))

	for i, b := range m.Content {
		blocks[i] = toBlockDTO(b)
	}

	return messageDTO{Role: string(m.Role), Content: blocks}
}

func toBlockDTO(b core.ContentBlock) blockDTO {
	switch v := b.(type) {
	case core.TextBlock:
		return blockDTO{Type: v.BlockType(), Text: v.Text}
	case core.ToolUseBlock:
		return blockDTO{Type: v.BlockType(), ID: v.ID, Name: v.Name, Input: v.Input}
	case core.ToolResultBlock:
		return blockDTO{Type: v.BlockType(), ToolUseID: v.ToolUseID, Content: v.Content, IsError: v.IsError}
	case core.ImageBlock:
		return blockDTO{Type: v.BlockType(), MediaType: v.MediaType, Data: base64.StdEncoding.EncodeToString(v.Data)}
	default:
		return blockDTO{Type: "unknown"}
	}
}

// ---- DTO -> core (lettura)

func (d sessionDTO) toSession() *Session {
	msgs := make([]core.Message, len(d.Messages))

	for i, m := range d.Messages {
		msgs[i] = m.toCore()
	}

	return &Session{
		ID:         d.ID,
		Title:      d.Title,
		Model:      d.Model,
		Provider:   d.Provider,
		Agent:      d.Agent,
		Plan:       d.Plan,
		CreatedAt:  d.CreatedAt,
		UpdatedAt:  d.UpdatedAt,
		memory:     core.NewInMemoryFrom(msgs),
		Compaction: d.Compaction,
		Context:    d.Context,

		Delegations: d.Delegations,
		AnsweredBy:  d.AnsweredBy,
		Drafts:      d.Drafts,
	}
}

func (d messageDTO) toCore() core.Message {
	blocks := make([]core.ContentBlock, 0, len(d.Content))

	for _, b := range d.Content {
		if cb := b.toCore(); cb != nil {
			blocks = append(blocks, cb)
		}
	}

	return core.Message{Role: core.Role(d.Role), Content: blocks}
}

func (d blockDTO) toCore() core.ContentBlock {
	switch d.Type {
	case "text":
		return core.TextBlock{Text: d.Text}
	case "tool_use":
		return core.ToolUseBlock{ID: d.ID, Name: d.Name, Input: d.Input}
	case "tool_result":
		return core.ToolResultBlock{ToolUseID: d.ToolUseID, Content: d.Content, IsError: d.IsError}
	case "image":
		data, err := base64.StdEncoding.DecodeString(d.Data)
		if err != nil {
			return nil
		}
		return core.ImageBlock{MediaType: d.MediaType, Data: data}
	default:
		return nil
	}
}
