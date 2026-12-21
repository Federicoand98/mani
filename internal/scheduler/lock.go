package scheduler

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrLocked: another process holds the agent's lock.
var ErrLocked = errors.New("lock: held by another mani process")

// LockedError says who holds the lock.
type LockedError struct{ PID int }

func (e *LockedError) Error() string {
	return fmt.Sprintf("agent already running in another mani process (pid %d)", e.PID)
}

func (e *LockedError) Unwrap() error { return ErrLocked }

// The holder touches the file every lockBeat; a file untouched for lockStale
// belongs to a process that died, and the next one takes it over.
var (
	lockBeat  = 10 * time.Second
	lockStale = 30 * time.Second
)

// Lock is held by one process at a time, across mani run and mani web: a file
// with the holder's PID, kept alive by a heartbeat on its mtime. Stdlib only,
// so it behaves the same on every OS.
type Lock struct {
	path string
	pid  string
	stop chan struct{}
	done chan struct{}
	lost chan struct{}
	once sync.Once
}

// LockPath is the lock of the agent defined by manifest:
// <manifest dir>/.mani/locks/<manifest file>.lock.
func LockPath(manifest string) (string, error) {
	abs, err := filepath.Abs(manifest)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(abs), ".mani", "locks", filepath.Base(abs)+".lock"), nil
}

// AcquireLock takes the lock at path, or returns a *LockedError when a live
// process holds it.
func AcquireLock(path string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("lock: %w", err)
	}
	pid := strconv.Itoa(os.Getpid())

	tookOver := false
	for attempt := 0; attempt < 5; attempt++ {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			_, werr := f.WriteString(pid + "\n")
			if cerr := f.Close(); werr == nil {
				werr = cerr
			}
			if werr != nil {
				_ = os.Remove(path)
				return nil, fmt.Errorf("lock: %w", werr)
			}
			l := &Lock{path: path, pid: pid, stop: make(chan struct{}), done: make(chan struct{}), lost: make(chan struct{})}
			go l.heartbeat(lockBeat)
			return l, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("lock: %w", err)
		}

		fi, serr := os.Stat(path)
		if errors.Is(serr, os.ErrNotExist) {
			continue // released meanwhile
		}
		if serr != nil || tookOver || time.Since(fi.ModTime()) < lockStale {
			return nil, &LockedError{PID: holder(path)}
		}
		// ponytail: two processes taking over the same stale lock at the same
		// instant can both win; a rename-and-verify takeover if that matters.
		if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return nil, &LockedError{PID: holder(path)}
		}
		tookOver = true
	}
	return nil, &LockedError{PID: holder(path)}
}

func holder(path string) int {
	b, _ := os.ReadFile(path)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}

// Lost is closed when the lock stops being ours (another process took it over
// after a stall, or the file was removed): the holder must stop its daemon.
func (l *Lock) Lost() <-chan struct{} { return l.lost }

func (l *Lock) heartbeat(every time.Duration) {
	defer close(l.done)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-t.C:
			b, err := os.ReadFile(l.path)
			if errors.Is(err, os.ErrNotExist) || (err == nil && strings.TrimSpace(string(b)) != l.pid) {
				close(l.lost)
				return
			}
			now := time.Now()
			_ = os.Chtimes(l.path, now, now) // a transient error: the next beat retries
		}
	}
}

// Release stops the heartbeat and removes the file, unless another process
// has taken the lock over meanwhile.
func (l *Lock) Release() error {
	var err error
	l.once.Do(func() {
		close(l.stop)
		<-l.done // no Chtimes in flight: on Windows it would block the read and the remove
		if strconv.Itoa(holder(l.path)) != l.pid {
			return
		}
		if rerr := os.Remove(l.path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			err = fmt.Errorf("lock: %w", rerr)
		}
	})
	return err
}
