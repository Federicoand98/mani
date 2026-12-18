package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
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
