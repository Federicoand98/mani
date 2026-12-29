package journal

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// PORT

type Journal interface {
	Start(rec RunRecord) error
	Append(ev RunEvent) error
	Finish(runID string, out RunOutcome) error
	Get(runID string) (RunRecord, error)
	List(f ListFilter) ([]RunMeta, error)
	// Close releases whatever the adapter holds. Adapters that hold nothing
	// return nil: the alternative is every owner type-asserting for it, which
	// is a contract each caller has to remember.
	Close() error
}

type RunOutcome struct {
	Status string         // "ok" | "error" | "cancelled"
	Result map[string]any // the structured result of the run
	Answer string         // the final text of the run
	Error  string         // why the run failed, when it did
}

type ListFilter struct {
	SessionID string
	Limit     int
	Status    string
	Since     time.Time
	// Before keeps the runs started strictly before it: the cursor of a
	// list that goes back in time one page at a time.
	Before time.Time
}

func (f ListFilter) matches(m RunMeta) bool {
	if f.SessionID != "" && m.SessionID != f.SessionID {
		return false
	}

	if f.Status != "" && m.Status != f.Status {
		return false
	}

	if !f.Since.IsZero() && m.StartedAt.Before(f.Since) {
		return false
	}

	if !f.Before.IsZero() && !m.StartedAt.Before(f.Before) {
		return false
	}

	return true
}

// Events
type EventKind string

const (
	EvRunStart   EventKind = "run_start"
	EvLLMCall    EventKind = "llm_call"
	EvLLMReponse EventKind = "llm_response"
	EvToolCall   EventKind = "tool_call"
	EvToolResult EventKind = "tool_result"
	EvGuardrail  EventKind = "guardrail" // Data["action"] = "deny" | "mask" (vedi recordGovernance)
	// EvPermission is the answer to a tool set to "ask": Data["decision"] is
	// one of the Decision* values below.
	EvPermission EventKind = "permission"
	EvRunEnd     EventKind = "run_end"
)

type RunEvent struct {
	RunID string         `json:"run_id"`
	Seq   int            `json:"seq"`
	At    time.Time      `json:"at"`
	Depth int            `json:"depth"` // 0 = root, >= 0 child
	Kind  EventKind      `json:"kind"`
	Data  map[string]any `json:"data,omitempty"`
}

// Who acts, in the Data of every event with a Depth above 0: the subagent and
// who delegated to it. A subagent without a name has only DataCaller. Both are
// absent when the agent of the run acts, and in runs recorded before they existed.
const (
	DataAgent  = "agent"
	DataCaller = "caller"
)

// The answers an "ask" can get, as EvPermission records them.
const (
	DecisionAllowed       = "allowed"        // a person allowed this call
	DecisionAllowedAlways = "allowed_always" // a person allowed the tool for the rest of the session
	DecisionRemembered    = "remembered"     // allowed earlier, nobody was asked this time
	DecisionDenied        = "denied"         // a person said no
	DecisionExpired       = "expired"        // a person could have answered, nobody did in time
	DecisionUnattended    = "unattended"     // nobody to ask: a trigger, mani run, an API call
)

// Where a Decision came from, as EvPermission records it in Data["origin"].
// Absent when the client that decided does not say (the terminal, mani serve)
// and when a request could not be parked.
const (
	OriginWeb        = "web"        // a person, in mani web
	OriginTimeout    = "timeout"    // nobody decided before the request expired
	OriginRestart    = "restart"    // mani stopped while the request was waiting
	OriginUnattended = "unattended" // nobody to ask
)

// Denied reports whether a permission decision stopped the call.
func Denied(decision string) bool {
	return decision == DecisionDenied || decision == DecisionExpired || decision == DecisionUnattended
}

// Agent is who ran: the manifest's identity when the run started.
type Agent struct {
	Name     string `json:"name,omitempty"`
	Manifest string `json:"manifest,omitempty"` // the file it was read from, as its runner named it
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

// Limits are the limits in force when the run started, so a later change to
// the manifest does not rewrite what this run was allowed. Zero means none.
type Limits struct {
	MaxTokens     int    `json:"max_tokens,omitempty"`
	MaxToolCalls  int    `json:"max_tool_calls,omitempty"`
	MaxIterations int    `json:"max_iterations,omitempty"`
	MaxDuration   string `json:"max_duration,omitempty"`
}

type Summary struct {
	LLMCalls  int `json:"llm_calls"`
	ToolCalls int `json:"tool_calls"`
	InTokens  int `json:"in_tokens"`
	OutTokens int `json:"out_tokens"`
	Blocked   int `json:"blocked"`
	Masked    int `json:"masked"`
	Errors    int `json:"errors"`
}

// RunRecord: header + logs. Agent, Task, Answer, Error and Limits are empty in
// runs recorded before they existed.
type RunRecord struct {
	ID        string         `json:"id"`
	SessionID string         `json:"session_id,omitempty"`
	Source    string         `json:"source"`
	Agent     Agent          `json:"agent,omitzero"`
	Task      string         `json:"task,omitempty"`
	Limits    Limits         `json:"limits,omitzero"`
	StartedAt time.Time      `json:"started_at"`
	EndedAt   time.Time      `json:"ended_at,omitempty"`
	Status    string         `json:"status"`
	Summary   Summary        `json:"summary"`
	Answer    string         `json:"answer,omitempty"`
	Error     string         `json:"error,omitempty"`
	Results   map[string]any `json:"results,omitempty"`
	Events    []RunEvent     `json:"events,omitempty"`
}

// RunMeta: header without Events: useful for List()
type RunMeta struct {
	ID        string    `json:"id"`
	SessionID string    `json:"session_id,omitempty"`
	Source    string    `json:"source"`
	Agent     string    `json:"agent,omitempty"` // the agent's name
	Task      string    `json:"task,omitempty"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at,omitempty"`
	Status    string    `json:"status"`
	Summary   Summary   `json:"summary"`
}

func (r *RunRecord) Meta() RunMeta {
	return RunMeta{
		ID: r.ID, SessionID: r.SessionID, Source: r.Source, Agent: r.Agent.Name, Task: r.Task,
		StartedAt: r.StartedAt, EndedAt: r.EndedAt, Status: r.Status, Summary: r.Summary,
	}
}

// apply: adds an event to Events and updates the Summary/Header.
// The only source of truth for the meaning of an event.
func (r *RunRecord) Apply(ev RunEvent) {
	r.Events = append(r.Events, ev)

	switch ev.Kind {
	case EvRunStart:
		if r.StartedAt.IsZero() {
			r.StartedAt = ev.At
		}
		if s, ok := ev.Data["source"].(string); ok && r.Source == "" {
			r.Source = s
		}
		if s, ok := ev.Data["session_id"].(string); ok && r.SessionID == "" {
			r.SessionID = s
		}
		if r.Agent == (Agent{}) {
			r.Agent = Agent{Name: str(ev.Data, "agent"), Manifest: str(ev.Data, "manifest"),
				Provider: str(ev.Data, "provider"), Model: str(ev.Data, "model")}
		}
		if r.Task == "" {
			r.Task = str(ev.Data, "task")
		}
		if l, ok := ev.Data["limits"].(map[string]any); ok && r.Limits == (Limits{}) {
			r.Limits = Limits{MaxTokens: IntFrom(l, "max_tokens"), MaxToolCalls: IntFrom(l, "max_tool_calls"),
				MaxIterations: IntFrom(l, "max_iterations"), MaxDuration: str(l, "max_duration")}
		}
		if r.Status == "" {
			r.Status = "running"
		}

	case EvLLMReponse:
		r.Summary.LLMCalls++
		r.Summary.InTokens += IntFrom(ev.Data, "in_tokens")
		r.Summary.OutTokens += IntFrom(ev.Data, "out_tokens")

	case EvToolResult:
		r.Summary.ToolCalls++
		if b, _ := ev.Data["is_error"].(bool); b {
			r.Summary.Errors++
		}

	case EvPermission:
		if Denied(str(ev.Data, "decision")) {
			r.Summary.Blocked++
		}

	case EvGuardrail:
		switch ev.Data["action"].(string) {
		case "deny":
			r.Summary.Blocked++
		case "mask":
			r.Summary.Masked++
		}

	case EvRunEnd:
		r.EndedAt = ev.At
		if s, ok := ev.Data["status"].(string); ok {
			r.Status = s
		}

		if res, ok := ev.Data["result"].(map[string]any); ok {
			r.Results = res
		}
		r.Answer = str(ev.Data, "answer")
		r.Error = str(ev.Data, "error")
	}
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

// StartData is the payload of the run_start event of rec: what Apply reads
// back. Adapters that store events use it so they all write the same keys.
func StartData(rec RunRecord) map[string]any {
	data := map[string]any{"source": rec.Source, "session_id": rec.SessionID}
	for k, v := range map[string]string{"agent": rec.Agent.Name, "manifest": rec.Agent.Manifest,
		"provider": rec.Agent.Provider, "model": rec.Agent.Model, "task": rec.Task} {
		if v != "" {
			data[k] = v
		}
	}
	if rec.Limits != (Limits{}) {
		l := map[string]any{}
		for k, v := range map[string]int{"max_tokens": rec.Limits.MaxTokens, "max_tool_calls": rec.Limits.MaxToolCalls,
			"max_iterations": rec.Limits.MaxIterations} {
			if v != 0 {
				l[k] = v
			}
		}
		if rec.Limits.MaxDuration != "" {
			l["max_duration"] = rec.Limits.MaxDuration
		}
		data["limits"] = l
	}
	return data
}

// EndData is the payload of the run_end event of out.
func EndData(out RunOutcome) map[string]any {
	data := map[string]any{"status": out.Status}
	if out.Result != nil {
		data["result"] = out.Result
	}
	if out.Answer != "" {
		data["answer"] = out.Answer
	}
	if out.Error != "" {
		data["error"] = out.Error
	}
	return data
}

// IntFrom reads an integer field from event data, whatever JSON made of it.
func IntFrom(m map[string]any, k string) int {
	switch v := m[k].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

func sortMetaNewestFirst(ms []RunMeta) {
	sort.Slice(ms, func(i, j int) bool {
		return ms[i].StartedAt.After(ms[j].StartedAt)
	})
}

// ======================================================
// ADAPTERS
// ======================================================

// == InMemory ==

type InMemory struct {
	mu    sync.Mutex
	runs  map[string]*RunRecord
	order []string
	max   int
}

func NewInMemory(max int) *InMemory {
	if max <= 0 {
		max = 100
	}
	return &InMemory{runs: make(map[string]*RunRecord), max: max}
}

func (j *InMemory) Start(rec RunRecord) error {
	j.mu.Lock()
	defer j.mu.Unlock()

	if _, exists := j.runs[rec.ID]; exists {
		return nil
	}

	if rec.Status == "" {
		rec.Status = "running"
	}

	cp := rec // copia
	j.runs[rec.ID] = &cp
	j.order = append(j.order, rec.ID)

	// eviction
	for len(j.order) > j.max {
		oldest := j.order[0]
		j.order = j.order[1:]
		delete(j.runs, oldest)
	}

	return nil
}

func (j *InMemory) Append(ev RunEvent) error {
	j.mu.Lock()
	defer j.mu.Unlock()

	rec, ok := j.runs[ev.RunID]
	if !ok {
		return nil
	}

	rec.Apply(ev)
	return nil
}

func (j *InMemory) Finish(runID string, out RunOutcome) error {
	j.mu.Lock()
	defer j.mu.Unlock()

	rec, ok := j.runs[runID]
	if !ok {
		return nil
	}

	rec.EndedAt = time.Now()
	rec.Status = out.Status
	rec.Results = out.Result
	rec.Answer = out.Answer
	rec.Error = out.Error
	return nil
}

func (j *InMemory) Get(runID string) (RunRecord, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	rec, ok := j.runs[runID]
	if !ok {
		return RunRecord{}, fmt.Errorf("run %q not found", runID)
	}

	cp := *rec
	cp.Events = append([]RunEvent(nil), rec.Events...)
	return cp, nil
}

// Close: nothing to release, the ring buffer dies with the process.
func (j *InMemory) Close() error { return nil }

func (j *InMemory) List(f ListFilter) ([]RunMeta, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	out := make([]RunMeta, 0, len(j.runs))
	for _, rec := range j.runs {
		m := rec.Meta()
		if !f.matches(m) {
			continue
		}
		out = append(out, rec.Meta())
	}

	sortMetaNewestFirst(out)

	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}

	return out, nil
}

// == JSONL ==

type JSONL struct {
	dir string
	mu  sync.Mutex
	seq map[string]int
}

func NewJSONL(dir string) (*JSONL, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("journal: mkdir %s: %w", dir, err)
	}

	return &JSONL{dir: dir, seq: make(map[string]int)}, nil
}

func (j *JSONL) path(runID string) string {
	return filepath.Join(j.dir, runID+".jsonl")
}

func (j *JSONL) writeEvent(ev RunEvent) error {
	j.mu.Lock()
	ev.Seq = j.seq[ev.RunID]
	j.seq[ev.RunID]++
	j.mu.Unlock()

	if ev.At.IsZero() {
		ev.At = time.Now()
	}

	f, err := os.OpenFile(j.path(ev.RunID), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}

	if _, err := f.Write(append(line, '\n')); err != nil {
		return err
	}

	return nil
}

func (j *JSONL) Start(rec RunRecord) error {
	return j.writeEvent(RunEvent{
		RunID: rec.ID, At: rec.StartedAt, Kind: EvRunStart, Data: StartData(rec),
	})
}

func (j *JSONL) Append(ev RunEvent) error {
	return j.writeEvent(ev)
}

func (j *JSONL) Finish(runID string, out RunOutcome) error {
	return j.writeEvent(RunEvent{RunID: runID, At: time.Now(), Kind: EvRunEnd, Data: EndData(out)})
}

func (j *JSONL) readRun(runID string) (RunRecord, error) {
	f, err := os.Open(j.path(runID))
	if err != nil {
		return RunRecord{}, fmt.Errorf("journal: open %s: %w", runID, err)
	}
	defer f.Close()

	rec := RunRecord{ID: runID}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var ev RunEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		rec.Apply(ev)
	}
	if err := sc.Err(); err != nil {
		return RunRecord{}, err
	}

	// Zero eventi leggibili = file corrotto o troncato. Senza questo controllo
	// readRun restituirebbe un RunRecord col solo ID, e List lo mostrerebbe come
	// una run fantasma senza data ne' stato.
	if len(rec.Events) == 0 {
		return RunRecord{}, fmt.Errorf("journal: %s: no readable events", runID)
	}

	return rec, nil
}

func (j *JSONL) Get(runID string) (RunRecord, error) {
	return j.readRun(runID)
}

// Close: nothing to release, each event opens and closes its own file.
func (j *JSONL) Close() error { return nil }

func (j *JSONL) List(f ListFilter) ([]RunMeta, error) {
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		return nil, err
	}

	out := make([]RunMeta, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || filepath.Ext(name) != ".jsonl" {
			continue
		}

		if !f.Since.IsZero() {
			if info, err := e.Info(); err == nil && info.ModTime().Before(f.Since) {
				continue
			}
		}

		id := name[:len(name)-len(".jsonl")]
		rec, err := j.readRun(id)
		if err != nil {
			continue
		}

		m := rec.Meta()
		if !f.matches(m) {
			continue
		}

		out = append(out, rec.Meta())
	}

	sortMetaNewestFirst(out)
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}

	return out, nil
}

// == Multi ==

type Multi struct {
	sinks []Journal
}

func NewMulti(sinks ...Journal) *Multi {
	return &Multi{sinks: sinks}
}

func (m *Multi) Start(rec RunRecord) error {
	for _, j := range m.sinks {
		_ = j.Start(rec)
	}
	return nil
}

func (m *Multi) Append(ev RunEvent) error {
	for _, j := range m.sinks {
		_ = j.Append(ev)
	}
	return nil
}

func (m *Multi) Finish(runID string, out RunOutcome) error {
	for _, j := range m.sinks {
		_ = j.Finish(runID, out)
	}
	return nil
}

// Get asks the sinks in order: a run of a previous process is only on disk.
func (m *Multi) Get(runID string) (rec RunRecord, err error) {
	for _, j := range m.sinks {
		if rec, err = j.Get(runID); err == nil {
			return rec, nil
		}
	}
	return rec, err
}

func (m *Multi) List(f ListFilter) ([]RunMeta, error) {
	return m.sinks[0].List(f)
}

func (m *Multi) Close() error {
	var firstErr error
	for _, j := range m.sinks {
		if err := j.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// DefaultRetention is how many runs a journal keeps when the manifest does not say.
const DefaultRetention = 100

// Retention resolves a configured retention: zero or negative means the default.
func Retention(n int) int {
	if n <= 0 {
		return DefaultRetention
	}
	return n
}
