package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestSecrets_RoundTrip(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	a, err := LoadAuth()
	if err != nil {
		t.Fatal(err)
	}
	a.Set("openai", Credential{Type: CredAPI, Key: "sk"})
	a.SetSecret("GITHUB_TOKEN", "ghp_1")
	a.SetSecret("OTHER", "x")
	if err := SaveAuth(a); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(AuthPath())
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Errorf("auth.json mode = %o, want 600", perm)
	}

	b, err := LoadAuth()
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := b.Secret("GITHUB_TOKEN"); !ok || v != "ghp_1" {
		t.Errorf("Secret(GITHUB_TOKEN) = %q, %v", v, ok)
	}
	if c, ok := b.Get("openai"); !ok || c.Key != "sk" {
		t.Errorf("provider Credential lost next to the Secrets: %+v", c)
	}

	b.DeleteSecret("OTHER")
	if err := SaveAuth(b); err != nil {
		t.Fatal(err)
	}
	c, _ := LoadAuth()
	if _, ok := c.Secret("OTHER"); ok {
		t.Error("deleted Secret still there")
	}
	if v, ok := LookupSecret("GITHUB_TOKEN"); !ok || v != "ghp_1" {
		t.Errorf("LookupSecret = %q, %v", v, ok)
	}
	if _, ok := LookupSecret("MISSING"); ok {
		t.Error("LookupSecret found a missing name")
	}
}

func TestSecrets_OldFileWithoutSection(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(AuthPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AuthPath(), []byte(`{"providers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := LoadAuth()
	if err != nil {
		t.Fatal(err)
	}
	a.SetSecret("A", "1") // must not panic on a nil map
	if v, _ := a.Secret("A"); v != "1" {
		t.Errorf("Secret(A) = %q", v)
	}
}

func TestUpdateAuth_Concurrent(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("S%d", i)
			errs <- UpdateAuth(func(a *Auth) { a.SetSecret(name, name) })
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	a, err := LoadAuth()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("S%d", i)
		if v, ok := a.Secret(name); !ok || v != name {
			t.Errorf("Secret(%s) = %q, %v: a concurrent update was lost", name, v, ok)
		}
	}
}

func TestAuthMCPCredentials_RoundTrip(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	exp := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	want := Credential{
		Type: CredOAuth, Access: "at", Refresh: "rt", ExpiresAt: exp,
		ClientID: "cid", ClientSecret: "csec", TokenURL: "https://auth.example/token",
	}
	url := "https://mcp.example.com/mcp"
	if err := UpdateAuth(func(a *Auth) {
		a.Set("openai", Credential{Type: CredAPI, Key: "sk"})
		a.MCP = map[string]Credential{url: want}
	}); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(AuthPath())
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]map[string]map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("auth.json: %v", err)
	}
	for _, k := range []string{"client_id", "client_secret", "token_url", "refresh", "access", "expires_at"} {
		if _, ok := doc["mcp"][url][k]; !ok {
			t.Errorf("auth.json mcp[%q] has no %q: %s", url, k, raw)
		}
	}

	a, err := LoadAuth()
	if err != nil {
		t.Fatal(err)
	}
	got := a.MCP[url]
	if !got.ExpiresAt.Equal(exp) {
		t.Errorf("ExpiresAt = %v, want %v", got.ExpiresAt, exp)
	}
	got.ExpiresAt = exp
	if got != want {
		t.Errorf("MCP[%q] = %+v, want %+v", url, got, want)
	}
	if c, ok := a.Get("openai"); !ok || c.Key != "sk" {
		t.Errorf("provider Credential lost next to MCP: %+v", c)
	}
}

func TestAuthWithoutMCPStillLoads(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	old := `{"providers":{"copilot":{"type":"oauth","refresh":"gh","access":"cp"}},"secrets":{"A":"1"}}`
	if err := os.MkdirAll(filepath.Dir(AuthPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AuthPath(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}

	a, err := LoadAuth()
	if err != nil {
		t.Fatalf("LoadAuth: %v", err)
	}
	if len(a.MCP) != 0 {
		t.Errorf("MCP = %v, want empty", a.MCP)
	}
	if c, ok := a.Get("copilot"); !ok || c.Refresh != "gh" || c.ClientID != "" {
		t.Errorf("copilot Credential = %+v", c)
	}
	if v, _ := a.Secret("A"); v != "1" {
		t.Errorf("Secret(A) = %q", v)
	}
}
