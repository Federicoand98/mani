// Package sharedfiletest holds a file the way another process would, to test the
// callers of sharedfile. It exists on Windows only, where that makes them fail.
package sharedfiletest

import (
	"syscall"
	"testing"
	"time"

	"github.com/Federicoand98/mani/internal/sharedfile"
)

// Lock opens path with no sharing: nobody can read, replace or remove it until
// the returned function runs.
func Lock(t *testing.T, path string) (unlock func()) {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	open := true
	unlock = func() {
		if open {
			open = false
			syscall.CloseHandle(h)
		}
	}
	t.Cleanup(unlock)
	return unlock
}

// OnWait replaces the wait between two attempts with fn, for this test.
func OnWait(t *testing.T, fn func(time.Duration)) {
	old := sharedfile.Sleep
	sharedfile.Sleep = fn
	t.Cleanup(func() { sharedfile.Sleep = old })
}

// UnlockOnWait locks path until the first wait: the operation under test must
// fail once and then succeed.
func UnlockOnWait(t *testing.T, path string) {
	t.Helper()
	unlock := Lock(t, path)
	OnWait(t, func(time.Duration) { unlock() })
}
