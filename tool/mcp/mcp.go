// Package mcp makes mani a Model Context Protocol client.
//
// It connects to an MCP server (stdio, Streamable HTTP or legacy HTTP+SSE), lists its tools and adapts them
// to tool.Tool, so tools written in any language become available to the agent.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"sync"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/tool"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// ServerSpec represents an MCP server specification: stdio (Command) or remote (URL).
type ServerSpec struct {
	Name    string
	Command string
	Args    []string
	URL     string
	Headers map[string]string // sent on every HTTP request (url only)
	Tools   []string          // empty = every tool of the server
	Risk    core.RiskLevel
}

type Session struct {
	sess      *mcpsdk.ClientSession
	tools     []tool.Tool
	transport string
}

func (s *Session) Tools() []tool.Tool { return s.tools }
func (s *Session) Close() error       { return s.sess.Close() }

// Transport is the transport the session uses: "streamable", "sse" or "stdio".
func (s *Session) Transport() string { return s.transport }

// headerTransport adds the server's headers to every request and remembers the
// status of the first response (the initialize POST), to decide the SSE fallback.
type headerTransport struct {
	host    string // headers go only to the server's host, never across a redirect
	headers map[string]string
	once    sync.Once
	first   int
}

func (h *headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == h.host {
		req = req.Clone(req.Context())
		for k, v := range h.headers {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err == nil {
		h.once.Do(func() { h.first = resp.StatusCode })
	}
	return resp, err
}

// connectURL tries Streamable HTTP; on 400, 404 or 405 to the initialize it falls back
// to the deprecated HTTP+SSE transport (M7-3).
func connectURL(ctx context.Context, client *mcpsdk.Client, spec ServerSpec) (*mcpsdk.ClientSession, string, error) {
	u, err := url.Parse(spec.URL)
	if err != nil {
		return nil, "", err
	}
	ht := &headerTransport{host: u.Host, headers: spec.Headers}
	sess, err := client.Connect(ctx, &mcpsdk.StreamableClientTransport{
		Endpoint: spec.URL, HTTPClient: &http.Client{Transport: ht},
	}, nil)
	if err == nil {
		return sess, "streamable", nil
	}
	switch ht.first {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed:
	default:
		return nil, "", err
	}
	sess, err2 := client.Connect(ctx, &mcpsdk.SSEClientTransport{
		Endpoint: spec.URL, HTTPClient: &http.Client{Transport: &headerTransport{host: u.Host, headers: spec.Headers}},
	}, nil)
	if err2 != nil {
		return nil, "", fmt.Errorf("streamable http: %w; sse fallback: %w", err, err2)
	}
	return sess, "sse", nil
}

func Connect(ctx context.Context, spec ServerSpec) (*Session, error) {
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "mani", Version: "0.1"}, nil)

	var (
		sess      *mcpsdk.ClientSession
		transport string
		err       error
	)
	switch {
	case spec.URL != "":
		sess, transport, err = connectURL(ctx, client, spec)
	case spec.Command != "":
		transport = "stdio"
		sess, err = client.Connect(ctx, &mcpsdk.CommandTransport{Command: exec.Command(spec.Command, spec.Args...)}, nil)
	default:
		return nil, fmt.Errorf("[mcp %q]: no command and url", spec.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("[mcp %q]: connect error: %w", spec.Name, err)
	}

	risk := spec.Risk
	if risk == core.RiskNone { // zero value = non impostato → default prudente
		risk = core.RiskExecute
	}

	var tools []tool.Tool
	seen := map[string]bool{}
	for t, err := range sess.Tools(ctx, nil) { // every page of tools/list
		if err != nil {
			sess.Close()
			return nil, fmt.Errorf("[mcp %q]: list tools error: %w", spec.Name, err)
		}
		seen[t.Name] = true
		if len(spec.Tools) == 0 || slices.Contains(spec.Tools, t.Name) {
			tools = append(tools, newMcpTool(sess, t, risk))
		}
	}
	var missing []string
	for _, n := range spec.Tools {
		if !seen[n] {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		sess.Close()
		return nil, fmt.Errorf("[mcp %q]: tools not offered by the server: %s", spec.Name, strings.Join(missing, ", "))
	}

	return &Session{sess: sess, tools: tools, transport: transport}, nil
}

// ------------------- MCP Tool Adapter ----------------------------
type mcpTool struct {
	sess   *mcpsdk.ClientSession
	name   string
	desc   string
	risk   core.RiskLevel
	schema tool.ToolSchema
}

func newMcpTool(sess *mcpsdk.ClientSession, t *mcpsdk.Tool, risk core.RiskLevel) *mcpTool {
	return &mcpTool{
		sess: sess, name: t.Name, desc: t.Description, risk: risk,
		schema: tool.ToolSchema{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: convertSchema(t.InputSchema),
		},
	}
}

func (m *mcpTool) Name() string              { return m.name }
func (m *mcpTool) Description() string       { return m.desc }
func (m *mcpTool) RiskLevel() core.RiskLevel { return m.risk }
func (m *mcpTool) Schema() tool.ToolSchema   { return m.schema }

func (m *mcpTool) Execute(ctx context.Context, input map[string]any) (string, error) {
	res, err := m.sess.CallTool(ctx, &mcpsdk.CallToolParams{Name: m.name, Arguments: input})
	if err != nil {
		return "", fmt.Errorf("[mcp %q]: execute error: %w", m.name, err)
	}

	var b strings.Builder
	for _, r := range res.Content {
		if tc, ok := r.(*mcpsdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}

	out := b.String()
	if out == "" && res.StructuredContent != nil {
		if data, err := json.Marshal(res.StructuredContent); err == nil {
			out = string(data)
		}
	}
	if res.IsError {
		return "", fmt.Errorf("[mcp %q]: error: %s", m.name, out)
	}

	return out, nil
}
