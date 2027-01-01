package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/tool"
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

// ------------------- Reconnect (M7-8) ----------------------------

// countingServer builds an MCP server with one tool "work" that counts its runs and,
// when block is non-nil, waits for ctx or block before answering.
func countingServer(runs *atomic.Int32, block <-chan struct{}) *mcpsdk.Server {
	return countingServerStarted(runs, block, nil)
}

// countingServerStarted is countingServer that also closes started when the tool runs.
func countingServerStarted(runs *atomic.Int32, block <-chan struct{}, started chan struct{}) *mcpsdk.Server {
	s := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fake", Version: "0"}, nil)
	s.AddTool(&mcpsdk.Tool{Name: "work", InputSchema: map[string]any{"type": "object"}},
		func(ctx context.Context, _ *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			if runs.Add(1) == 1 && started != nil {
				close(started)
			}
			if block != nil {
				select {
				case <-ctx.Done():
				case <-block:
				}
			}
			return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "done"}}}, nil
		})
	return s
}

func streamable(srv *mcpsdk.Server) http.Handler {
	return mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return srv }, nil)
}

// rpcWatcher counts initialize POSTs and lets a test intercept the first tools/call POST.
type rpcWatcher struct {
	next  http.Handler
	inits atomic.Int32
	// onCall, if set, handles the first tools/call POST instead of next.
	onCall func(w http.ResponseWriter, req *http.Request)
	used   atomic.Bool
}

func (h *rpcWatcher) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	method := ""
	if req.Method == http.MethodPost {
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		var msg struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &msg)
		method = msg.Method
	}
	if method == "initialize" {
		h.inits.Add(1)
	}
	if method == "tools/call" && h.onCall != nil && h.used.CompareAndSwap(false, true) {
		h.onCall(w, req)
		return
	}
	h.next.ServeHTTP(w, req)
}

func workTool(t *testing.T, sess *Session) tool.Tool {
	t.Helper()
	tools := sess.Tools()
	if len(tools) != 1 {
		t.Fatalf("tools = %d, want 1", len(tools))
	}
	return tools[0]
}

// A 404 on a call with a session id means the server forgot the session: mani opens a
// new one and repeats the call once (M7-8).
func TestReconnectOnSessionExpired(t *testing.T) {
	var runs atomic.Int32
	h := &rpcWatcher{next: streamable(countingServer(&runs, nil))}
	h.onCall = func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Mcp-Session-Id") == "" {
			t.Errorf("tools/call without Mcp-Session-Id")
		}
		http.Error(w, "session not found", http.StatusNotFound)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	sess := connect(t, ServerSpec{Name: "remote", URL: ts.URL})
	out, err := workTool(t, sess).Execute(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Execute after expired session: %v", err)
	}
	if out != "done" {
		t.Errorf("Execute = %q, want done", out)
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("tool ran %d times, want 1", n)
	}
	if n := h.inits.Load(); n != 2 {
		t.Errorf("initialize sent %d times, want 2 (one reconnect)", n)
	}
}

// The server restarts on the same address: the old session is gone, the call is
// repeated on a new one.
func TestReconnectAfterServerRestart(t *testing.T) {
	var runs atomic.Int32
	a := httptest.NewServer(streamable(countingServer(&runs, nil)))
	addr := a.Listener.Addr().String()
	sess := connect(t, ServerSpec{Name: "remote", URL: a.URL})
	a.CloseClientConnections()
	a.Close()

	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Skipf("cannot listen again on %s: %v", addr, err)
	}
	b := httptest.NewUnstartedServer(streamable(countingServer(&runs, nil)))
	b.Listener.Close()
	b.Listener = l
	b.Start()
	t.Cleanup(func() { b.CloseClientConnections(); b.Close() })

	out, err := workTool(t, sess).Execute(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Execute after server restart: %v", err)
	}
	if out != "done" {
		t.Errorf("Execute = %q, want done", out)
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("tool ran %d times, want 1", n)
	}
}

// A timeout happens after the call was sent: it is never repeated.
func TestNoRetryAfterTimeout(t *testing.T) {
	var runs atomic.Int32
	release, started := make(chan struct{}), make(chan struct{})
	h := &rpcWatcher{next: streamable(countingServerStarted(&runs, release, started))}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	sess := connect(t, ServerSpec{Name: "remote", URL: ts.URL})
	t.Cleanup(func() { close(release) })

	// The deadline expires once the tool is running, never before the POST arrives.
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	go func() {
		<-started
		cancel(context.DeadlineExceeded)
	}()
	if _, err := workTool(t, sess).Execute(ctx, map[string]any{}); err == nil {
		t.Fatal("Execute succeeded, want timeout error")
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("tool ran %d times, want 1", n)
	}
	if n := h.inits.Load(); n != 1 {
		t.Errorf("initialize sent %d times, want 1 (no reconnect after send)", n)
	}
}

// discardWriter swallows the response so the client never sees it.
type discardWriter struct{ h http.Header }

func (d *discardWriter) Header() http.Header         { return d.h }
func (d *discardWriter) Write(p []byte) (int, error) { return len(p), nil }
func (d *discardWriter) WriteHeader(int)             {}
func (d *discardWriter) Flush()                      {}

// The connection drops after the tool ran: the call is not repeated.
func TestNoRetryOnInterruptedResponse(t *testing.T) {
	var runs atomic.Int32
	h := &rpcWatcher{}
	h.next = streamable(countingServer(&runs, nil))
	h.onCall = func(w http.ResponseWriter, req *http.Request) {
		h.next.ServeHTTP(&discardWriter{h: http.Header{}}, req)
		if runs.Load() != 1 {
			t.Errorf("tool did not run before the abort")
		}
		panic(http.ErrAbortHandler)
	}
	ts := httptest.NewUnstartedServer(h)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.Start()
	t.Cleanup(ts.Close)
	sess := connect(t, ServerSpec{Name: "remote", URL: ts.URL})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := workTool(t, sess).Execute(ctx, map[string]any{}); err == nil {
		t.Fatal("Execute succeeded, want error")
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("tool ran %d times, want 1", n)
	}
	if n := h.inits.Load(); n != 1 {
		t.Errorf("initialize sent %d times, want 1 (no reconnect after send)", n)
	}
}

// The server is gone for good: the one reconnect fails and Execute returns an error.
func TestReconnectFailsWhenServerGone(t *testing.T) {
	var runs atomic.Int32
	ts := httptest.NewServer(streamable(countingServer(&runs, nil)))
	sess := connect(t, ServerSpec{Name: "remote", URL: ts.URL})
	ts.CloseClientConnections()
	ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := workTool(t, sess).Execute(ctx, map[string]any{}); err == nil {
		t.Fatal("Execute succeeded, want error")
	}
	if ctx.Err() != nil {
		t.Error("Execute only returned at the deadline: it hung on a dead server")
	}
}

// dialFailOnce, when armed, fails the next tools/call POST with a dial error, as if
// the server refused the connection: nothing was sent. It is installed once, before
// any test runs, so no test writes baseTransport while a session goroutine reads it.
type dialFailOnce struct{ armed atomic.Bool }

var dialFail = &dialFailOnce{}

func init() { baseTransport = dialFail }

func (d *dialFailOnce) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost && req.Body != nil {
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		if bytes.Contains(body, []byte(`"tools/call"`)) && d.armed.CompareAndSwap(true, false) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
		}
	}
	return http.DefaultTransport.RoundTrip(req)
}

// A connection refused before sending: mani reconnects and repeats the call once.
func TestReconnectOnDialRefused(t *testing.T) {
	dialFail.armed.Store(true)
	t.Cleanup(func() { dialFail.armed.Store(false) })

	var runs atomic.Int32
	h := &rpcWatcher{next: streamable(countingServer(&runs, nil))}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	sess := connect(t, ServerSpec{Name: "remote", URL: ts.URL})

	if _, err := workTool(t, sess).Execute(context.Background(), map[string]any{}); err != nil {
		t.Fatalf("Execute after refused dial: %v", err)
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("tool ran %d times, want 1", n)
	}
	if n := h.inits.Load(); n != 2 {
		t.Errorf("initialize sent %d times, want 2 (one reconnect)", n)
	}
}

// After Close, a call fails and never opens a new session.
func TestNoReconnectAfterClose(t *testing.T) {
	var runs atomic.Int32
	h := &rpcWatcher{next: streamable(countingServer(&runs, nil))}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	sess, err := Connect(context.Background(), ServerSpec{Name: "remote", URL: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	work := workTool(t, sess)
	sess.Close()

	if _, err := work.Execute(context.Background(), map[string]any{}); err == nil {
		t.Fatal("Execute after Close succeeded")
	}
	if n := h.inits.Load(); n != 1 {
		t.Errorf("initialize sent %d times, want 1 (no reconnect after Close)", n)
	}
}

// The risk is used as given: the default per transport is the caller's (app.mcpRisk),
// so a declared risk: none must not turn into execute here.
func TestRiskUsedAsGiven(t *testing.T) {
	ts := httptest.NewServer(mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return newFakeServer("a") }, nil))
	t.Cleanup(ts.Close)
	for _, want := range []core.RiskLevel{core.RiskNone, core.RiskNetwork, core.RiskExecute} {
		sess := connect(t, ServerSpec{Name: "s", URL: ts.URL, Risk: want})
		if got := sess.Tools()[0].RiskLevel(); got != want {
			t.Errorf("risk %v, want %v", got, want)
		}
	}
}
