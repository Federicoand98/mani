package sharedfile_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Federicoand98/mani/internal/sharedfile"
	"github.com/Federicoand98/mani/internal/sharedfile/sharedfiletest"
)

func TestGivesUpOnAFileThatStaysInUse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	for _, p := range []string{path, path + ".tmp"} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sharedfiletest.Lock(t, path)

	for name, op := range map[string]func() error{
		"read":    func() error { _, err := sharedfile.Read(path); return err },
		"replace": func() error { return sharedfile.Replace(path+".tmp", path) },
		"remove":  func() error { return sharedfile.Remove(path) },
	} {
		var total time.Duration
		sharedfiletest.OnWait(t, func(d time.Duration) { total += d })
		if err := op(); err == nil {
			t.Errorf("%s: no error on a file in use", name)
		}
		if total == 0 || total > time.Second {
			t.Errorf("%s: waited %v in all, want at most a second", name, total)
		}
	}
}
