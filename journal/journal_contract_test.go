package journal_test

import (
	"maps"
	"os"
	"path/filepath"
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

// A file written before events said who acts: a subagent's have only a depth.
func TestJSONL_ReadsEventsWithoutWhoActs(t *testing.T) {
	dir := t.TempDir()
	const old = `{"run_id":"old","seq":0,"at":"2026-01-02T03:04:05Z","depth":0,"kind":"run_start","data":{"source":"cli","agent":"monitor"}}
{"run_id":"old","seq":1,"at":"2026-01-02T03:04:06Z","depth":1,"kind":"tool_result","data":{"tool":"read","is_error":true}}
{"run_id":"old","seq":2,"at":"2026-01-02T03:04:07Z","depth":0,"kind":"run_end","data":{"status":"ok"}}
`
	if err := os.WriteFile(filepath.Join(dir, "old.jsonl"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	j, err := journal.NewJSONL(dir)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := j.Get("old")
	if err != nil || len(rec.Events) != 3 {
		t.Fatalf("Get = %+v, %v, want three events", rec, err)
	}
	if rec.Agent.Name != "monitor" || rec.Status != "ok" || rec.Summary.ToolCalls != 1 || rec.Summary.Errors != 1 {
		t.Errorf("run = %+v", rec.Meta())
	}
	if ev := rec.Events[1]; ev.Depth != 1 || !maps.Equal(ev.Data, map[string]any{"tool": "read", "is_error": true}) {
		t.Errorf("event of the subagent = %+v, want it as written", ev)
	}
}
