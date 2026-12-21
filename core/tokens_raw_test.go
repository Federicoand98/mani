package core

import (
	"encoding/json"
	"testing"
)

// A tool with a raw schema (MCP) is sent with that schema only, so the estimate
// must not count the typed fields beside it a second time.
func TestEstimateRequestTokens_RawSchemaCountedOnce(t *testing.T) {
	raw := json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Words to search for in the workspace, as the user wrote them."}}}`)
	typed := ToolInputSchema{Type: "object", Properties: map[string]ToolProperty{
		"query": {Type: "string", Description: "Words to search for in the workspace, as the user wrote them."},
	}}
	both := []ToolDefinition{{Name: "search", InputSchema: ToolInputSchema{Type: typed.Type, Properties: typed.Properties, Raw: raw}}}
	onlyRaw := []ToolDefinition{{Name: "search", InputSchema: ToolInputSchema{Raw: raw}}}

	got, err := EstimateRequestTokens(nil, both)
	if err != nil {
		t.Fatal(err)
	}
	want, err := EstimateRequestTokens(nil, onlyRaw)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("estimate with raw and typed fields = %d, want %d (raw only)", got, want)
	}
	if both[0].InputSchema.Properties == nil {
		t.Error("the estimate changed the caller's tools")
	}
}
