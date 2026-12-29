package sharedfile_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Federicoand98/mani/internal/sharedfile"
)

func TestReadReplaceRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	if err := os.WriteFile(path+".tmp", []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := sharedfile.Replace(path+".tmp", path); err != nil {
		t.Fatal(err)
	}
	if data, err := sharedfile.Read(path); err != nil || string(data) != "new" {
		t.Errorf("Read = %q, %v", data, err)
	}
	if err := sharedfile.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func TestAMissingFileIsNotRetried(t *testing.T) {
	old := sharedfile.Sleep
	sharedfile.Sleep = func(time.Duration) { t.Error("waited for a file that does not exist") }
	defer func() { sharedfile.Sleep = old }()

	path := filepath.Join(t.TempDir(), "none")
	if _, err := sharedfile.Read(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Read: %v", err)
	}
	if err := sharedfile.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Remove: %v", err)
	}
}
