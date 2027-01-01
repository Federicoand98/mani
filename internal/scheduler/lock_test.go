package scheduler

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func lockFile(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), ".mani", "locks", "agent.yaml.lock")
}

func TestLock_SecondAcquireFailsUntilReleased(t *testing.T) {
	path := lockFile(t)

	l, err := AcquireLock(path)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}

	_, err = AcquireLock(path)
	var held *LockedError
	if !errors.As(err, &held) || !errors.Is(err, ErrLocked) {
		t.Fatalf("second acquire: want LockedError wrapping ErrLocked, got %v", err)
	}
	if held.PID != os.Getpid() {
		t.Fatalf("holder pid = %d, want %d", held.PID, os.Getpid())
	}

	if err := l.Release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("release left the file: %v", err)
	}

	l2, err := AcquireLock(path)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	_ = l2.Release()
}

func TestLock_StaleLockIsTakenOver(t *testing.T) {
	path := lockFile(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// a process that died without releasing: its heartbeat stopped long ago
	if err := os.WriteFile(path, []byte("999999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * lockStale)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}

	l, err := AcquireLock(path)
	if err != nil {
		t.Fatalf("stale lock not taken over: %v", err)
	}
	defer l.Release()

	b, _ := os.ReadFile(path)
	if string(b) != strconv.Itoa(os.Getpid())+"\n" {
		t.Fatalf("lock file = %q, want our pid", b)
	}
}

func TestLock_HeartbeatKeepsItFresh(t *testing.T) {
	beat, stale := lockBeat, lockStale
	lockBeat, lockStale = 5*time.Millisecond, time.Hour
	t.Cleanup(func() { lockBeat, lockStale = beat, stale })

	path := lockFile(t)
	l, err := AcquireLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()

	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if time.Since(fi.ModTime()) < time.Hour {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("heartbeat never refreshed the mtime")
		}
		time.Sleep(5 * time.Millisecond)
	}

	if _, err := AcquireLock(path); !errors.Is(err, ErrLocked) {
		t.Fatalf("a refreshed lock must stay held, got %v", err)
	}
}

func TestLock_ReleaseKeepsALockTakenOverBySomeoneElse(t *testing.T) {
	path := lockFile(t)
	l, err := AcquireLock(path)
	if err != nil {
		t.Fatal(err)
	}
	// another process judged us dead and took the lock
	if err := os.WriteFile(path, []byte("999999\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_ = l.Release()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("release removed someone else's lock: %v", err)
	}
}

func TestLockPath_SameManifestSamePath(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	a, err := LockPath("agent.yaml")
	if err != nil {
		t.Fatal(err)
	}
	b, err := LockPath(filepath.Join(dir, "sub", "..", "agent.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("%q != %q", a, b)
	}
	if want := filepath.Join(dir, ".mani", "locks", "agent.yaml.lock"); a != want {
		t.Fatalf("LockPath = %q, want %q", a, want)
	}
}

func TestLock_HolderNoticesItLostTheLock(t *testing.T) {
	beat := lockBeat
	lockBeat = 5 * time.Millisecond
	t.Cleanup(func() { lockBeat = beat })

	path := lockFile(t)
	l, err := AcquireLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()

	// after a stall, another process judged us dead and took the lock
	if err := os.WriteFile(path, []byte("999999\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	select {
	case <-l.Lost():
	case <-time.After(2 * time.Second):
		t.Fatal("Lost() not closed after a takeover")
	}

	b, _ := os.ReadFile(path)
	if string(b) != "999999\n" {
		t.Fatalf("the old holder touched the new lock: %q", b)
	}
}
