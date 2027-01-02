package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/server/wire"
	"github.com/Federicoand98/mani/session"
)

// folderAnswer is the body of GET /api/folders/active and POST /api/folders/open.
type folderAnswer struct {
	Path      string   `json:"path"`
	Home      string   `json:"home"`
	Recent    []string `json:"recent"`
	Schedules int      `json:"schedules"`
	Replying  int      `json:"replying"`
	Found     *struct {
		Path          string `json:"path"`
		Agents        int    `json:"agents"`
		Conversations int    `json:"conversations"`
	} `json:"found"`
}

// consoleEnv is a chatEnv talking to a Console; srv and dir follow the active folder.
type consoleEnv struct {
	*chatEnv
	c    *Console
	stop func()
}

// newConsoleEnv serves dir (a new folder when "") with a Home not created yet.
func newConsoleEnv(t *testing.T, opt Options) *consoleEnv {
	t.Helper()
	e := &consoleEnv{chatEnv: newChatEnv(t), stop: func() {}}
	if opt.Dir == "" {
		opt.Dir = t.TempDir()
	}
	if opt.Home == "" {
		opt.Home = filepath.Join(t.TempDir(), "mani")
	}
	t.Cleanup(func() { e.stop() })
	e.restart(opt)
	return e
}

// restart is mani closed and started again: a new Console and a new sign-in.
func (e *consoleEnv) restart(opt Options) {
	e.t.Helper()
	e.stop()
	opt.Version, opt.Assets, opt.Token = "test", assets, "tok"
	c := NewConsole(opt)
	hs := httptest.NewServer(c.Handler())
	e.stop = sync.OnceFunc(func() {
		hs.Close()
		c.Close()
	})
	c.StartDaemons()
	jar, _ := cookiejar.New(nil)
	e.client = &http.Client{Jar: jar}
	res, err := e.client.Get(hs.URL + "/?t=tok")
	if err != nil {
		e.t.Fatal(err)
	}
	res.Body.Close()
	u, _ := url.Parse(hs.URL)
	cookies := jar.Cookies(u)
	if len(cookies) == 0 {
		e.t.Fatal("no session cookie")
	}
	e.cookie = cookies[0].Name + "=" + cookies[0].Value
	e.c, e.base, e.srv, e.dir = c, hs.URL, c.current(), opt.Dir
}

func (e *consoleEnv) active() folderAnswer {
	e.t.Helper()
	var a folderAnswer
	if code := e.api("GET", "/api/folders/active", "", &a); code != 200 {
		e.t.Fatalf("active folder: %d", code)
	}
	return a
}

func (e *consoleEnv) open(path string) folderAnswer {
	e.t.Helper()
	var a folderAnswer
	if code := e.api("POST", "/api/folders/open", `{"path":`+quote(path)+`}`, &a); code != 200 || a.Path != path {
		e.t.Fatalf("open %s: %d %+v", path, code, a)
	}
	e.srv, e.dir = e.c.current(), path
	return a
}

func TestConsole_SwitchingStopsTheOldFolderAndStartsTheNew(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	write(t, a, "a.yaml", triggered("a", "1h"))
	write(t, b, "agents/b.yaml", triggered("b", "1h"))
	e := newConsoleEnv(t, Options{Dir: a})
	eventually(t, "a active", activeWithNext(e.chatEnv, "a.yaml"))
	if got := e.active(); got.Path != a || got.Schedules != 1 || got.Replying != 0 || len(got.Recent) != 0 || got.Found != nil {
		t.Errorf("before the switch: %+v", got)
	}
	old, _ := hostState(e.chatEnv, "a.yaml")

	// The same cookie goes on working after each switch.
	if got := e.open(b); !slices.Equal(got.Recent, []string{a}) {
		t.Errorf("recent = %q, want the folder left", got.Recent)
	}
	// Already true when open returns, without waiting.
	if !old.Daemon.Triggers()[0].Next.IsZero() {
		t.Error("the daemon of the folder left is still running")
	}
	if _, err := os.Stat(filepath.Join(a, ".mani", "locks", "a.yaml.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the lock of the folder left was not released: %v", err)
	}
	eventually(t, "b active", activeWithNext(e.chatEnv, "agents/b.yaml"))
	if got := e.active(); got.Schedules != 1 {
		t.Errorf("schedules in the new folder = %d, want 1", got.Schedules)
	}
	var h Health
	if e.api("GET", "/api/health", "", &h); h.Dir != b {
		t.Errorf("health dir = %q, want %q", h.Dir, b)
	}

	// Paths now resolve in the new folder only.
	if code := e.api("GET", "/api/agents/file/agents/b.yaml", "", nil); code != 200 {
		t.Errorf("an agent of the new folder: %d", code)
	}
	if code := e.api("GET", "/api/agents/file/a.yaml", "", nil); code != 404 {
		t.Errorf("an agent of the folder left: %d, want 404", code)
	}
	if _, err := e.c.current().resolve("../"+filepath.Base(a)+"/a.yaml", true); err == nil {
		t.Error("a path out of the new folder was accepted")
	}

	if got := e.open(a); !slices.Equal(got.Recent, []string{b}) {
		t.Errorf("recent after the return = %q, want %q", got.Recent, b)
	}
	eventually(t, "a active again", activeWithNext(e.chatEnv, "a.yaml"))
}

func TestConsole_SwitchingSavesAndStopsTheReplyInProgress(t *testing.T) {
	e := newConsoleEnv(t, Options{})
	e.ollama.set(func(f *fakeOllama) { f.hold = true })
	first, conv := e.dir, e.create()
	ws := e.mustDial(conv.ID)
	ws.send(wire.ClientMsg{Type: "input", Input: "a long question"})
	if m := ws.nextTurnEvent(); m.Type != "token" {
		t.Fatalf("first message = %+v", m)
	}
	if got := e.active().Replying; got != 1 {
		t.Errorf("replying = %d, want 1", got)
	}

	old := e.srv
	if got := e.open(t.TempDir()); got.Replying != 0 {
		t.Errorf("replying in the new folder = %d, want 0", got.Replying)
	}
	if old.chats.running(conv.ID) {
		t.Error("the reply of the folder left is still being written")
	}
	saved, err := os.ReadFile(filepath.Join(first, ".mani", "sessions", conv.ID+".json"))
	if err != nil || !strings.Contains(string(saved), "a long question") {
		t.Errorf("the conversation was not saved: %v\n%s", err, saved)
	}
	var list ConversationList
	if e.api("GET", "/api/conversations", "", &list); len(list.Conversations) != 0 {
		t.Errorf("the new folder lists the conversations of the old one: %+v", list)
	}
}

func TestConsole_AFolderThatDoesNotOpenLeavesTheOldOneActive(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.yaml", triggered("a", "1h"))
	write(t, dir, "sub/keep.txt", "")
	e := newConsoleEnv(t, Options{Dir: dir})
	eventually(t, "a active", activeWithNext(e.chatEnv, "a.yaml"))
	old, _ := hostState(e.chatEnv, "a.yaml")
	// relative, missing, a file, empty
	for _, path := range []string{"sub", filepath.Join(dir, "missing"), filepath.Join(dir, "a.yaml"), ""} {
		var res APIError
		if code := e.api("POST", "/api/folders/open", `{"path":`+quote(path)+`}`, &res); code != 400 || res.Error == "" {
			t.Errorf("open %q: %d %q, want 400 with a reason", path, code, res.Error)
		}
		if got := e.active(); got.Path != dir || got.Schedules != 1 || len(got.Recent) != 0 {
			t.Errorf("after refusing %q: %+v", path, got)
		}
		if st, _ := hostState(e.chatEnv, "a.yaml"); e.c.current() != e.srv || st.Daemon != old.Daemon || old.Daemon.Triggers()[0].Next.IsZero() {
			t.Errorf("refusing %q stopped or replaced the daemon of the active folder", path)
		}
	}
}

func TestConsole_RecentFolders(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "mani")
	e := newConsoleEnv(t, Options{Home: home})
	folders := []string{}
	for i := range 10 {
		p := filepath.Join(root, "p"+strconv.Itoa(i))
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
		e.open(p)
		folders = append([]string{p}, folders...) // newest first
	}
	if got := e.active().Recent; !slices.Equal(got, folders[1:9]) {
		t.Errorf("recent = %q\nwant the 8 before the active one: %q", got, folders[1:9])
	}

	if err := os.RemoveAll(folders[1]); err != nil {
		t.Fatal(err)
	}
	if got := e.active().Recent; slices.Contains(got, folders[1]) || got[0] != folders[2] {
		t.Errorf("recent with a removed folder = %q", got)
	}

	// Home is created when opened, and is never one of the recent folders.
	if got := e.open(home); got.Home != home || got.Recent[0] != folders[0] {
		t.Errorf("Home opened: %+v", got)
	}
	if fi, err := os.Stat(filepath.Join(home, "agents")); err != nil || !fi.IsDir() {
		t.Errorf("Home was not created with agents/: %v", err)
	}
	e.open(folders[0])
	want := e.active().Recent
	if slices.Contains(want, home) {
		t.Errorf("Home is listed among the recent folders: %q", want)
	}

	if _, err := os.Stat(filepath.Join(home, ".mani", "folders.json")); err != nil {
		t.Errorf("the recent folders are not in Home: %v", err)
	}
	e.restart(Options{Dir: home, Home: home})
	if got := e.active().Recent; got[0] != folders[0] || !slices.Contains(got, want[0]) {
		t.Errorf("recent after a restart = %q, want %q first, then %q", got, folders[0], want)
	}
}

func TestConsole_NoticesWhatTheStartingFolderHolds(t *testing.T) {
	agents := func(t *testing.T, dir string) {
		write(t, dir, "a.yaml", goodAgent)
		write(t, dir, "agents/b.yaml", goodAgent)
		write(t, dir, "deeper/c.yaml", goodAgent) // never a scan of the whole tree
		write(t, dir, "notes.yaml", "title: not an agent\n")
	}
	conversation := func(t *testing.T, dir string) {
		st, err := session.NewFileStore(filepath.Join(dir, ".mani", "sessions"))
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Save(session.New("m")); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name                  string
		seed                  func(*testing.T, string)
		inHome, isActive      bool
		agents, conversations int // both 0: no notice
	}{
		{name: "agents", seed: agents, agents: 2},
		{name: "conversations", seed: conversation, conversations: 1},
		{name: "nothing", seed: func(t *testing.T, dir string) { write(t, dir, "deeper/c.yaml", goodAgent) }},
		{name: "inside Home", seed: agents, inHome: true},
		{name: "the active folder", seed: agents, isActive: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			opt := Options{Home: filepath.Join(root, "mani"), StartedIn: filepath.Join(root, "project")}
			if tc.inHome {
				opt.StartedIn = filepath.Join(opt.Home, "project")
			}
			tc.seed(t, opt.StartedIn)
			if tc.isActive {
				opt.Dir = opt.StartedIn
			}
			got := newConsoleEnv(t, opt).active().Found
			if tc.agents+tc.conversations == 0 {
				if got != nil {
					t.Errorf("found = %+v, want none", *got)
				}
				return
			}
			if got == nil || got.Path != opt.StartedIn || got.Agents != tc.agents || got.Conversations != tc.conversations {
				t.Errorf("found = %+v, want %d agents and %d conversations in %s", got, tc.agents, tc.conversations, opt.StartedIn)
			}
		})
	}
}

func TestConsole_TheNoticeComesOnce(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer func(e *consoleEnv, home, project string)
	}{
		{"dismissed", func(e *consoleEnv, _, _ string) {
			if code := e.api("POST", "/api/folders/dismiss", "", nil); code != 204 {
				e.t.Fatalf("dismiss: %d, want 204", code)
			}
		}},
		{"opened", func(e *consoleEnv, home, project string) {
			e.open(project)
			e.open(home)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			home, project, other := filepath.Join(root, "mani"), filepath.Join(root, "project"), filepath.Join(root, "other")
			write(t, project, "a.yaml", goodAgent)
			write(t, other, "a.yaml", goodAgent)
			if err := EnsureHome(home); err != nil {
				t.Fatal(err)
			}
			opt := Options{Dir: home, Home: home, StartedIn: project}
			e := newConsoleEnv(t, opt)
			if e.active().Found == nil {
				t.Fatal("no notice the first time")
			}
			tc.answer(e, home, project)
			if got := e.active().Found; got != nil {
				t.Errorf("the notice is back: %+v", *got)
			}
			e.restart(opt)
			if got := e.active().Found; got != nil {
				t.Errorf("the notice is back after a restart: %+v", *got)
			}
			// Another folder has its own notice, and nothing was moved.
			opt.StartedIn = other
			e.restart(opt)
			if got := e.active().Found; got == nil || got.Path != other {
				t.Errorf("notice of another folder = %+v", got)
			}
			if _, err := os.Stat(filepath.Join(project, "a.yaml")); err != nil {
				t.Errorf("the agent was moved: %v", err)
			}
			if left, err := os.ReadDir(filepath.Join(home, "agents")); err != nil || len(left) != 0 {
				t.Errorf("Home received %v, %v", left, err)
			}
		})
	}
}

// A page loaded for another folder must not act on the active one.
func TestConsole_APageOfAnotherFolderIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my agènts + 100%")
	write(t, dir, "a.yaml", goodAgent)
	e := newConsoleEnv(t, Options{Dir: dir})
	other := t.TempDir()
	send := func(method, path, body, folder string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, e.base+path, strings.NewReader(body))
		// What encodeURIComponent writes, up to characters that decode the same.
		req.Header.Set("X-Mani-Folder", strings.ReplaceAll(url.QueryEscape(folder), "+", "%20"))
		res, err := e.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	for _, tc := range []struct {
		method, path, body string
		stale, same        int // the status for a page of another folder, and of this one
	}{
		{"GET", "/api/health", "", 200, 200},
		{"GET", "/api/folders/active", "", 200, 200},
		{"GET", "/api/agents", "", 412, 200},
		{"POST", "/api/folders/open", `{"path":` + quote(other) + `}`, 412, 0},
		{"POST", "/api/folders/dismiss", "", 412, 204},
		{"DELETE", "/api/agents/file/a.yaml", "", 412, 0},
	} {
		code, body := send(tc.method, tc.path, tc.body, other)
		if code != tc.stale {
			t.Errorf("%s %s from another folder: %d %s, want %d", tc.method, tc.path, code, body, tc.stale)
		}
		var res APIError
		if code == 412 && (json.Unmarshal([]byte(body), &res) != nil || res.Error == "") {
			t.Errorf("%s %s: 412 without a reason: %s", tc.method, tc.path, body)
		}
		if tc.same != 0 {
			if code, body := send(tc.method, tc.path, tc.body, dir); code != tc.same {
				t.Errorf("%s %s from the active folder: %d %s, want %d", tc.method, tc.path, code, body, tc.same)
			}
		}
	}
	if got := e.active().Path; got != dir {
		t.Errorf("a refused open switched to %s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.yaml")); err != nil {
		t.Errorf("a refused delete removed the agent: %v", err)
	}
}

func TestConsole_TheFolderEndpointsAreProtected(t *testing.T) {
	e := newConsoleEnv(t, Options{})
	body := `{"path":` + quote(t.TempDir()) + `}`
	for _, tc := range []struct {
		method, path, cookie, origin string
		want                         int
	}{
		{"GET", "/api/folders/active", "", "", 401},
		{"POST", "/api/folders/open", "", "", 401},
		{"POST", "/api/folders/dismiss", "", "", 401},
		{"POST", "/api/folders/open", e.cookie, "http://evil.example", 403},
		{"POST", "/api/folders/dismiss", e.cookie, "http://evil.example", 403},
	} {
		r := httptest.NewRequest(tc.method, e.base+tc.path, strings.NewReader(body))
		r.Header.Set("Cookie", tc.cookie)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		e.c.Handler().ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s %s, origin %q: %d, want %d", tc.method, tc.path, tc.origin, w.Code, tc.want)
		}
	}
	if e.c.current() != e.srv {
		t.Error("a refused request switched the folder")
	}
}

// M9.5: the whole console holds to the public name, and the folder a page asks
// for is compared only for a browser that is signed in: the answer would
// confirm the path to anyone.
func TestConsole_PublicURLComesBeforeTheFolder(t *testing.T) {
	c := NewConsole(Options{Dir: t.TempDir(), Home: t.TempDir(), Assets: assets, Token: "tok", PublicURL: "https://mani.example"})
	t.Cleanup(c.Close)
	get := func(host, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://"+host+path, nil)
		for _, ck := range cookies {
			r.AddCookie(ck)
		}
		w := httptest.NewRecorder()
		c.Handler().ServeHTTP(w, r)
		return w
	}
	cookies := get("mani.example", "/?t=tok").Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure {
		t.Fatalf("login: cookies %v, want one, Secure", cookies)
	}
	for _, path := range []string{"/", "/api/folders/active", "/api/agents?folder=/other"} {
		if w := get("127.0.0.1:7878", path, cookies...); w.Code != http.StatusForbidden {
			t.Errorf("%s on the local address: %d, want 403", path, w.Code)
		}
	}
	if w := get("mani.example", "/api/agents?folder=/other"); w.Code != http.StatusUnauthorized {
		t.Errorf("another folder, not signed in: %d, want 401", w.Code)
	}
	if w := get("mani.example", "/api/agents?folder=/other", cookies...); w.Code != http.StatusPreconditionFailed {
		t.Errorf("another folder, signed in: %d, want 412", w.Code)
	}
}

func TestEnsureHome(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "mani")
	if err := EnsureHome(home); err != nil {
		t.Fatal(err)
	}
	write(t, home, "agents/a.yaml", goodAgent)
	if err := EnsureHome(home); err != nil {
		t.Errorf("a second time: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(home, "agents", "a.yaml")); err != nil || string(b) != goodAgent {
		t.Errorf("the existing agent changed: %q %v", b, err)
	}

	write(t, root, "taken", "a file")
	taken := filepath.Join(root, "taken")
	if err := EnsureHome(taken); err == nil || !strings.Contains(err.Error(), taken) {
		t.Errorf("a file in the way: %v, want an error naming %s", err, taken)
	}
}

// A chat whose MCP server never answers holds the lock a daemon needs to finish
// starting: the switch must end both, not wait for them.
func TestConsole_SwitchingEndsAnAgentThatNeverStarts(t *testing.T) {
	started := make(chan struct{})
	orig := buildAgent
	t.Cleanup(func() { buildAgent = orig })
	buildAgent = func(ctx context.Context, spec manifest.Spec, opts ...app.BuildOption) (*app.Runtime, error) {
		if spec.Identity.Name == "hung" {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return orig(ctx, spec, opts...)
	}
	a, b := t.TempDir(), t.TempDir()
	write(t, a, "hung.yaml", strings.Split(triggered("hung", "1h"), "run:")[0])
	e := newConsoleEnv(t, Options{Dir: a})

	old := e.srv
	go func() { _, _, _ = old.acquireChatAgent(old.chats.ctx, "hung.yaml", "", "") }()
	<-started
	// A daemon its scan had already let through. It may still start: reconcile
	// records it, so the switch ends it before its Runtime closes.
	late := triggered("late", "1h")
	write(t, a, "agents/late.yaml", late)
	old.daemons.reconcile("agents/late.yaml", filepath.Join(a, "agents", "late.yaml"), []byte(late), 0, false)
	eventually(t, "the daemon waits for its Runtime", func() bool {
		locks, _ := os.ReadDir(filepath.Join(a, "agents", ".mani", "locks"))
		return len(locks) > 0
	})

	done := make(chan int, 1)
	go func() { done <- e.api("POST", "/api/folders/open", `{"path":`+quote(b)+`}`, nil) }()
	select {
	case code := <-done:
		if code != 200 {
			t.Errorf("open: %d", code)
		}
	case <-time.After(10 * time.Second):
		old.chats.stop() // let the cleanup end
		t.Fatal("the switch waits for an agent that never starts")
	}
	if _, _, err := old.acquireAgent(context.Background(), "agents/late.yaml"); err == nil {
		t.Error("a folder left behind built a Runtime nobody would close")
	}
}

func TestConsole_AFolderThatIsALinkShowsItsAgents(t *testing.T) {
	real, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
	write(t, real, "agents/a.yaml", triggered("a", "1h"))
	if err := os.Symlink(real, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		// A junction needs no privilege, unlike a symlink.
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, real).CombinedOutput(); err != nil {
			t.Skipf("no links here: %v %s", err, out)
		}
	}
	e := newConsoleEnv(t, Options{})
	e.open(link)
	var l AgentList
	if code := e.api("GET", "/api/agents", "", &l); code != 200 || len(l.Agents) != 1 || l.Agents[0].Path != "agents/a.yaml" {
		t.Errorf("agents through a link: %d %+v", code, l.Agents)
	}
}

func TestConsole_CheckChangesNothing(t *testing.T) {
	a := t.TempDir()
	e := newConsoleEnv(t, Options{Dir: a})
	for path, want := range map[string]int{t.TempDir(): 200, e.c.opt.Home: 200, filepath.Join(a, "missing"): 400} {
		if code := e.api("POST", "/api/folders/open", `{"check":true,"path":`+quote(path)+`}`, nil); code != want {
			t.Errorf("check %s: %d, want %d", path, code, want)
		}
	}
	if got := e.active(); got.Path != a || len(got.Recent) != 0 {
		t.Errorf("a check changed the folder: %+v", got)
	}
	if _, err := os.Stat(e.c.opt.Home); err == nil {
		t.Error("a check created Home")
	}
	write(t, filepath.Dir(e.c.opt.Home), filepath.Base(e.c.opt.Home), "a file in its place")
	if code := e.api("POST", "/api/folders/open", `{"check":true,"path":`+quote(e.c.opt.Home)+`}`, nil); code != 400 {
		t.Errorf("check of a Home that is a file: %d, want 400", code)
	}
}

func TestConsole_AnUnreadableListOfFoldersIsNotReplaced(t *testing.T) {
	home := filepath.Join(t.TempDir(), "mani")
	write(t, home, ".mani/folders.json", "{ half")
	e := newConsoleEnv(t, Options{Home: home})
	e.open(t.TempDir())
	if b, _ := os.ReadFile(filepath.Join(home, ".mani", "folders.json")); string(b) != "{ half" {
		t.Errorf("folders.json rewritten: %s", b)
	}
}

// A browser cannot set headers on a WebSocket: the folder is in the query.
func TestConsole_ASocketOfAnotherFolderIsRefused(t *testing.T) {
	a := t.TempDir()
	e := newConsoleEnv(t, Options{Dir: a})
	const ws = "/api/conversations/none/ws?folder="
	if code := e.api("GET", ws+url.QueryEscape(a), "", nil); code != 404 {
		t.Errorf("socket of the active folder: %d", code)
	}
	if code := e.api("GET", ws+url.QueryEscape(t.TempDir()), "", nil); code != 412 {
		t.Errorf("socket of another folder: %d, want 412", code)
	}
}

func TestConsole_AMessageWhoseAgentIsStartingCounts(t *testing.T) {
	started := make(chan struct{})
	orig := buildAgent
	t.Cleanup(func() { buildAgent = orig })
	buildAgent = func(ctx context.Context, _ manifest.Spec, _ ...app.BuildOption) (*app.Runtime, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	a, b := t.TempDir(), t.TempDir()
	write(t, a, "hung.yaml", strings.Split(triggered("hung", "1h"), "run:")[0])
	e := newConsoleEnv(t, Options{Dir: a})
	old := e.srv
	st, err := old.chats.sessions()
	if err != nil {
		t.Fatal(err)
	}
	sess := session.New("")
	sess.Agent = "hung.yaml"
	if err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	refused := make(chan error, 1)
	go func() { refused <- old.chats.start(sess.ID, st, wire.ClientMsg{Type: "input", Input: "hi"}, nil) }()
	<-started
	if got := e.active(); got.Replying != 1 {
		t.Errorf("replying %d while the agent starts, want 1", got.Replying)
	}
	e.open(b)
	if err := <-refused; err == nil {
		t.Error("the message was accepted by a folder that closed")
	}
	if n := old.chats.replying(); n != 0 {
		t.Errorf("replying %d after the switch", n)
	}
	// A sign-in that ends now starts the agents of the new folder again.
	if e.c.shared.active.Load() != e.c.current() {
		t.Error("a sign-in would restart the agents of the folder left behind")
	}
}
