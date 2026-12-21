package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/tool"
)

// A property typed only through anyOf (as Notion's "parent") used to reach the
// provider as "type": "", which Anthropic rejects for the whole request.
func TestConvertSchemaKeepsTheServerSchema(t *testing.T) {
	in := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"parent": map[string]any{
				"description": "Where to create the folder.",
				"anyOf": []any{
					map[string]any{"type": "object", "properties": map[string]any{"page_id": map[string]any{"type": "string"}}},
					map[string]any{"type": "null"},
				},
			},
		},
		"required": []any{"parent"},
	}
	got := convertSchema(in)

	var raw, want any
	if err := json.Unmarshal(tool.ToDefinition(fakeTool{got}).InputSchema.Raw, &raw); err != nil {
		t.Fatalf("raw schema missing from the definition: %v", err)
	}
	b, _ := json.Marshal(in)
	_ = json.Unmarshal(b, &want)
	if gb, wb := mustJSON(raw), mustJSON(want); gb != wb {
		t.Errorf("raw schema\n got %s\nwant %s", gb, wb)
	}
	if got.Required[0] != "parent" {
		t.Errorf("typed fields lost: %+v", got)
	}
}

func TestConvertSchemaRaw(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		wantRaw bool
	}{
		// the typed conversion cannot decode a type list: Raw must not depend on it
		{"nullable field", `{"type":"object","properties":{"limit":{"type":["integer","null"]}}}`, true},
		// MCP requires an object schema; anything else keeps the typed fallback
		{"no top-level type", `{"properties":{"q":{"type":"string"}}}`, false},
		{"null schema", `null`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := convertSchema(json.RawMessage(c.in))
			if got.Type != "object" {
				t.Errorf("type = %q, want object", got.Type)
			}
			if c.wantRaw && string(got.Raw) != c.in {
				t.Errorf("raw = %s, want %s", got.Raw, c.in)
			}
			if !c.wantRaw && got.Raw != nil {
				t.Errorf("raw = %s, want none", got.Raw)
			}
		})
	}
}

type fakeTool struct{ s tool.InputSchema }

func (f fakeTool) Name() string        { return "create_folder" }
func (f fakeTool) Description() string { return "" }
func (f fakeTool) Schema() tool.ToolSchema {
	return tool.ToolSchema{Name: "create_folder", InputSchema: f.s}
}
func (f fakeTool) RiskLevel() core.RiskLevel { return core.RiskNetwork }
func (f fakeTool) Execute(context.Context, map[string]any) (string, error) {
	return "", nil
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
