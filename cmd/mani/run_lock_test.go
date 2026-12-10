package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Federicoand98/mani/internal/scheduler"
)

// A second mani run on the same manifest does not start the trigger daemon.
func TestRun_DaemonRefusedWhileAnotherHoldsTheLock(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "agent.yaml")
	manifest := "identity:\n  name: locker\n  provider: ollama\n  model: fake\n  prompt: test\n" +
		"run:\n  triggers:\n    - type: every\n      every: 1h\n      prompt: tick\n"
	if err := os.WriteFile(path, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	lockPath, err := scheduler.LockPath(path)
	if err != nil {
		t.Fatal(err)
	}
	held, err := scheduler.AcquireLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // if the lock were ignored, the daemon would stop at once instead of hanging
	err = runFromManifest(ctx, []string{"--config", path})
	if !errors.Is(err, scheduler.ErrLocked) {
		t.Fatalf("want ErrLocked, got %v", err)
	}
}
