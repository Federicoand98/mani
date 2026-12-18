package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

var testHeaders = map[string]string{"Authorization": "Bearer x", "X-Api-Key": "k"}

// newFakeServer builds an MCP server whose tools answer with their own name as text.
func newFakeServer(names ...string) *mcpsdk.Server {
	s := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fake", Version: "0"}, nil)
	for _, n := range names {
		name := n
		s.AddTool(&mcpsdk.Tool{Name: name, InputSchema: map[string]any{"type": "object"}},
			func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
				return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "ran " + name}}}, nil
			})
	}
	return s
}

// recorder wraps a handler and keeps the headers of every request it sees.
type recorder struct {
	next http.Handler
	mu   sync.Mutex
	reqs []recorded
}

type recorded struct {
	method string
	header http.Header
}

func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.reqs = append(r.reqs, recorded{req.Method, req.Header.Clone()})
	r.mu.Unlock()
	r.next.ServeHTTP(w, req)
}

// assertHeaders checks that every recorded request carried the configured headers,
// and that at least one request of each wanted method was seen.
func (r *recorder) assertHeaders(t *testing.T, methods ...string) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[string]bool{}
	for _, rq := range r.reqs {
		seen[rq.method] = true
		for k, v := range testHeaders {
			if got := rq.header.Get(k); got != v {
				t.Errorf("%s request: header %s = %q, want %q", rq.method, k, got, v)
			}
		}
	}
	for _, m := range methods {
		if !seen[m] {
			t.Errorf("no %s request recorded (seen %v)", m, seen)
		}
	}
}

func connect(t *testing.T, spec ServerSpec) *Session {
	t.Helper()
	sess, err := Connect(context.Background(), spec)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

func callFirst(t *testing.T, sess *Session) string {
	t.Helper()
	tools := sess.Tools()
	if len(tools) == 0 {
		t.Fatal("no tools")
	}
	out, err := tools[0].Execute(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	return out
}

func toolNames(sess *Session) []string {
	var names []string
	for _, tl := range sess.Tools() {
		names = append(names, tl.Name())
	}
	sort.Strings(names)
	return names
}

func TestConnectStreamableHTTPSendsHeaders(t *testing.T) {
	srv := newFakeServer("echo")
	rec := &recorder{next: mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return srv }, nil)}
	ts := httptest.NewServer(rec)
	t.Cleanup(ts.Close)

	sess := connect(t, ServerSpec{Name: "remote", URL: ts.URL, Headers: testHeaders})

	if got := sess.Transport(); got != "streamable" {
		t.Errorf("Transport() = %q, want streamable", got)
	}
	if out := callFirst(t, sess); out != "ran echo" {
		t.Errorf("Execute = %q, want %q", out, "ran echo")
	}
	rec.assertHeaders(t, http.MethodPost)
}

// rejectFirstPost answers POSTs without a sessionid (the Streamable initialize) with
// status, then lets the SSE handler serve everything else.
type rejectFirstPost struct {
	status int
	next   http.Handler
}

func (h rejectFirstPost) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Method == http.MethodPost && req.URL.Query().Get("sessionid") == "" {
		http.Error(w, "nope", h.status)
		return
	}
	h.next.ServeHTTP(w, req)
}

func TestConnectFallsBackToSSE(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int // 0 = plain SSE handler, which answers the initialize POST with 400
	}{
		{"400 from SSE handler", 0},
		{"404", http.StatusNotFound},
		{"405", http.StatusMethodNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newFakeServer("echo")
			var h http.Handler = mcpsdk.NewSSEHandler(func(*http.Request) *mcpsdk.Server { return srv }, nil)
			if tc.status != 0 {
				h = rejectFirstPost{status: tc.status, next: h}
			}
			rec := &recorder{next: h}
			ts := httptest.NewServer(rec)
			t.Cleanup(ts.Close)

			sess := connect(t, ServerSpec{Name: "legacy", URL: ts.URL, Headers: testHeaders})

			if got := sess.Transport(); got != "sse" {
				t.Errorf("Transport() = %q, want sse", got)
			}
			if out := callFirst(t, sess); out != "ran echo" {
				t.Errorf("Execute = %q, want %q", out, "ran echo")
			}
			rec.assertHeaders(t, http.MethodGet, http.MethodPost)
		})
	}
}

func TestConnectNoFallbackOnOtherErrors(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusUnauthorized} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var mu sync.Mutex
			var gets int
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodGet {
					mu.Lock()
					gets++
					mu.Unlock()
				}
				http.Error(w, "boom", status)
			}))
			t.Cleanup(ts.Close)

			sess, err := Connect(context.Background(), ServerSpec{Name: "broken", URL: ts.URL})
			if err == nil {
				sess.Close()
				t.Fatal("Connect succeeded, want error")
			}
			mu.Lock()
			defer mu.Unlock()
			if gets != 0 {
				t.Errorf("%d GET requests: fell back to SSE on %d", gets, status)
			}
		})
	}
}

func TestConnectToolsFilter(t *testing.T) {
	srv := newFakeServer("a", "b", "c")
	ts := httptest.NewServer(mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return srv }, nil))
	t.Cleanup(ts.Close)

	t.Run("keeps only listed", func(t *testing.T) {
		sess := connect(t, ServerSpec{Name: "f", URL: ts.URL, Tools: []string{"a", "c"}})
		if got, want := toolNames(sess), []string{"a", "c"}; !reflect.DeepEqual(got, want) {
			t.Errorf("tools = %v, want %v", got, want)
		}
	})
	t.Run("no filter keeps all", func(t *testing.T) {
		sess := connect(t, ServerSpec{Name: "f", URL: ts.URL})
		if got, want := toolNames(sess), []string{"a", "b", "c"}; !reflect.DeepEqual(got, want) {
			t.Errorf("tools = %v, want %v", got, want)
		}
	})
	t.Run("missing name is an error", func(t *testing.T) {
		sess, err := Connect(context.Background(), ServerSpec{Name: "f", URL: ts.URL, Tools: []string{"a", "zzz"}})
		if err == nil {
			sess.Close()
			t.Fatal("Connect succeeded, want error naming zzz")
		}
		if !strings.Contains(err.Error(), "zzz") {
			t.Errorf("error %q does not name the missing tool zzz", err)
		}
	})
}

func TestExecuteStructuredContentAsJSON(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fake", Version: "0"}, nil)
	srv.AddTool(&mcpsdk.Tool{Name: "count", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{}, StructuredContent: map[string]any{"n": 1}}, nil
		})
	ts := httptest.NewServer(mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return srv }, nil))
	t.Cleanup(ts.Close)

	sess := connect(t, ServerSpec{Name: "s", URL: ts.URL})
	out := callFirst(t, sess)

	var got any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("output %q is not JSON: %v", out, err)
	}
	if want := map[string]any{"n": float64(1)}; !reflect.DeepEqual(got, want) {
		t.Errorf("output = %v, want %v", got, want)
	}
}

// Headers from the manifest go only to the server's host: a redirect to another
// host must not carry the API key.
func TestHeaderTransportOnlyToServerHost(t *testing.T) {
	var leaked string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("X-Api-Key")
	}))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "k" {
			t.Errorf("server host did not get the header")
		}
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)

	u, _ := url.Parse(srv.URL)
	c := &http.Client{Transport: &headerTransport{host: u.Host, headers: map[string]string{"X-Api-Key": "k"}}}
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if leaked != "" {
		t.Fatalf("header leaked to another host: %q", leaked)
	}
}
