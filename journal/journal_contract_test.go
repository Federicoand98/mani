package journal_test

import (
	"testing"

	"github.com/Federicoand98/mani/journal"
	"github.com/Federicoand98/mani/journal/journaltest"
)

func TestContract_InMemory(t *testing.T) {
	journaltest.Run(t, journal.NewInMemory(10))
}

func TestContract_JSONL(t *testing.T) {
	j, err := journal.NewJSONL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	journaltest.Run(t, j)
}

// What the runtime actually uses when a journal is configured: memory in front
// of disk. The fan-out must not change what a reader sees.
func TestContract_Multi(t *testing.T) {
	disk, err := journal.NewJSONL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	journaltest.Run(t, journal.NewMulti(journal.NewInMemory(10), disk))
}

// A run of a previous process is only on disk: Get finds it there, so the
// next process can close it (app.Approvals.Recover).
func TestMulti_GetFallsBackToDisk(t *testing.T) {
	dir := t.TempDir()
	before, err := journal.NewJSONL(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := before.Start(journal.RunRecord{ID: "old"}); err != nil {
		t.Fatal(err)
	}
	disk, err := journal.NewJSONL(dir)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := journal.NewMulti(journal.NewInMemory(10), disk).Get("old")
	if err != nil || rec.Status != "running" {
		t.Fatalf("Get = %+v, %v; want the running run from disk", rec, err)
	}
	if _, err := journal.NewMulti(journal.NewInMemory(10), disk).Get("missing"); err == nil {
		t.Error("an unknown run has no error")
	}
}
