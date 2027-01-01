package ollama

import (
	"encoding/json"
	"testing"

	"github.com/Federicoand98/mani/core"
)

// An MCP tool's own JSON Schema goes to the provider untouched.
func TestMapToolsSendsTheRawSchema(t *testing.T) {
	raw := json.RawMessage(`{"type":"object","properties":{"parent":{"anyOf":[{"type":"string"},{"type":"null"}]}}}`)
	got := mapToolsToOllama([]core.ToolDefinition{{
		Name:        "create_folder",
		InputSchema: core.ToolInputSchema{Type: "object", Properties: map[string]core.ToolProperty{"parent": {}}, Raw: raw},
	}})
	b, err := json.Marshal(got[0].Function.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != string(raw) {
		t.Errorf("schema sent\n got %s\nwant %s", b, raw)
	}
}
