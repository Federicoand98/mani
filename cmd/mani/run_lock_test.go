package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

// Two agents on one durable queue would take each other's tasks.
func TestRun_DaemonRefusedWhileAnotherAgentHoldsTheQueue(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	queue := filepath.Join(dir, "state")
	path := filepath.Join(dir, "agent.yaml")
	manifest := "identity:\n  name: locker\n  provider: ollama\n  model: fake\n  prompt: test\n" +
		"run:\n  triggers:\n    - type: every\n      every: 1h\n      prompt: tick\n" +
		"  scheduler:\n    path: " + queue + "\n"
	if err := os.WriteFile(path, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	held, err := scheduler.AcquireLock(filepath.Join(queue, "queue.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = runFromManifest(ctx, []string{"--config", path})
	if !errors.Is(err, scheduler.ErrLocked) || !strings.Contains(err.Error(), "run.scheduler.path") {
		t.Fatalf("want the queue lock error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".mani", "locks", "agent.yaml.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the agent lock was kept after the refusal: %v", err)
	}
}
