package mcp

import (
	"encoding/json"
	"fmt"

	"github.com/Federicoand98/mani/tool"
)

// rawSchema: sottoinsieme di JSON Schema che ci serve. Passiamo per JSON per
// disaccoppiarci dal tipo concreto del SDK (Tool.InputSchema è `any`: può essere
// un *jsonschema.Schema, una map, ecc. — a noi basta il JSON).
type rawSchema struct {
	Type        string               `json:"type"`
	Description string               `json:"description"`
	Properties  map[string]rawSchema `json:"properties"`
	Items       *rawSchema           `json:"items"`
	Required    []string             `json:"required"`
	Enum        []any                `json:"enum"` // gli enum JSON Schema non sono per forza stringhe
}

// convertSchema converte l'inputSchema di un tool MCP nello schema esteso di mani,
// passando per JSON. Su qualunque errore degrada a un object vuoto (tool senza params).
func convertSchema(in any) tool.InputSchema {
	if in == nil {
		return tool.InputSchema{Type: "object"}
	}
	data, err := json.Marshal(in)
	if err != nil {
		return tool.InputSchema{Type: "object"}
	}
	// The model gets the server's schema untouched (Raw): the typed conversion
	// loses anyOf, oneOf, $ref and the like, and a property it cannot type would
	// reach the provider as "type": "", which providers reject. Raw does not
	// depend on that conversion, which fails on valid schemas such as
	// "type": ["string", "null"]. Only an object schema goes through as is, as
	// MCP requires; anything else keeps the typed fallback below.
	var top struct {
		Type any `json:"type"`
	}
	var raw json.RawMessage
	if json.Unmarshal(data, &top) == nil && top.Type == "object" {
		raw = data
	}

	var rs rawSchema
	if err := json.Unmarshal(data, &rs); err != nil {
		return tool.InputSchema{Type: "object", Raw: raw}
	}

	props := map[string]tool.PropertySchema{}
	for name, p := range rs.Properties {
		props[name] = toProp(p)
	}
	typ := rs.Type
	if typ == "" {
		typ = "object"
	}
	return tool.InputSchema{Type: typ, Properties: props, Required: rs.Required, Raw: raw}
}

func toProp(rs rawSchema) tool.PropertySchema {
	p := tool.PropertySchema{
		Type:        rs.Type,
		Description: rs.Description,
		Required:    rs.Required,
	}

	if vs := enumStrings(rs.Enum); len(vs) > 0 {
		p.Enum = &tool.EnumValues{Values: vs}
	}

	if rs.Items != nil {
		it := toProp(*rs.Items)
		p.Items = &it
	}
	if len(rs.Properties) > 0 {
		p.Properties = map[string]tool.PropertySchema{}
		for k, v := range rs.Properties {
			p.Properties[k] = toProp(v)
		}
	}
	return p
}

func enumStrings(vs []any) []string {
	if len(vs) == 0 {
		return nil
	}
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = fmt.Sprint(v)
	}
	return out
}
