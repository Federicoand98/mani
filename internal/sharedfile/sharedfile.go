// Package sharedfile reads, replaces and removes files that other goroutines or
// processes use at the same moment.
//
// Windows refuses these operations while someone else has the file open, or is
// replacing it, so there they are retried for a moment: about half a second in
// all. Elsewhere they are the plain os calls.
package sharedfile

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"syscall"
	"time"
)

const attempts = 8

// Sleep waits between two attempts. It is a variable only for the tests.
var Sleep = time.Sleep

// Read is os.ReadFile.
func Read(path string) (data []byte, err error) {
	err = retry(func() error {
		data, err = os.ReadFile(path)
		return err
	})
	return data, err
}

// Retry runs op, a call on a file that others may be using, for those who do not
// reach it by path (os.Root).
func Retry(op func() error) error { return retry(op) }

// Replace is os.Rename of tmp over path.
func Replace(tmp, path string) error {
	return retry(func() error { return os.Rename(tmp, path) })
}

// Remove is os.Remove.
func Remove(path string) error {
	return retry(func() error { return os.Remove(path) })
}

func retry(op func() error) error {
	wait := 4 * time.Millisecond
	for i := 1; ; i++ {
		err := op()
		if err == nil || i == attempts || !inUse(err) {
			return err
		}
		Sleep(wait)
		wait *= 2
	}
}

func inUse(err error) bool {
	const sharingViolation = syscall.Errno(32) // ERROR_SHARING_VIOLATION
	return runtime.GOOS == "windows" && (errors.Is(err, fs.ErrPermission) || errors.Is(err, sharingViolation))
}
