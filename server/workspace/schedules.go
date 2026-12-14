package workspace

import (
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/journal"
)

// triggerSources are the journal sources of the runs a daemon starts.
var triggerSources = map[string]bool{"cron": true, "daily": true, "webhook": true, "manual": true}

// lastRunScan bounds how far back a journal is read for the last trigger run.
// ponytail: a trigger run older than the newest 200 runs of its journal is
// not found; filter by source in the journals if chat-heavy agents hit it.
const lastRunScan = 200

// handleListSchedules: GET /api/schedules, the trigger daemon of every agent
// with run.triggers (M6-5, M6-7, M6-8).
func (s *Server) handleListSchedules(w http.ResponseWriter, _ *http.Request) {
	srcs, _, err := s.journals()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	opened, closeAll := openAll(srcs)
	defer closeAll()

	out := ScheduleList{Schedules: []Schedule{}}
	for _, h := range s.daemons.status() {
		name := h.Name
		if name == "" {
			name = strings.TrimSuffix(filepath.Base(h.Agent), filepath.Ext(h.Agent))
		}
		sc := Schedule{Agent: name, Path: h.Agent, State: h.State, Error: h.Err,
			Triggers: scheduleTriggers(h), Queue: ScheduleQueue{Durable: h.Queue != "", Path: h.Queue}}
		if h.Daemon != nil {
			if q, err := h.Daemon.QueueStats(); err == nil {
				sc.Queue.Stats = &QueueStats{Pending: q.Pending, Running: q.Running, Failed: q.Failed}
			}
		}
		sc.LastRun = lastTriggerRun(opened, h.Name, h.Agent)
		out.Schedules = append(out.Schedules, sc)
	}
	writeJSON(w, http.StatusOK, out)
}

// scheduleTriggers: from the running daemon, else as the manifest declares them.
func scheduleTriggers(h hostedStatus) []ScheduleTrigger {
	out := []ScheduleTrigger{}
	if h.Daemon != nil {
		for _, t := range h.Daemon.Triggers() {
			out = append(out, ScheduleTrigger{ID: t.ID, Type: t.Type, Next: stamp(t.Next), Last: stamp(t.Last), Error: t.Err})
		}
		return out
	}
	for _, t := range h.Triggers {
		out = append(out, ScheduleTrigger{ID: app.TriggerID(t), Type: t.Type})
	}
	return out
}

// lastTriggerRun is the newest run of the agent at rel started by a trigger or
// Run now. The journal does not record which trigger: the outcome is the
// agent's. name is identity.name as the journal records it, "" when unset.
func lastTriggerRun(opened []*journalSrc, name, rel string) *Run {
	var best *Run
	var at time.Time
	for _, src := range opened {
		if !slices.ContainsFunc(src.agents, func(a agentInfo) bool { return a.Path == rel }) {
			continue
		}
		metas, err := src.j.List(journal.ListFilter{Limit: lastRunScan})
		if err != nil {
			continue
		}
		for _, m := range metas { // newest first
			if m.Agent == name && triggerSources[m.Source] {
				if best == nil || m.StartedAt.After(at) {
					r := toRun(m, src)
					best, at = &r, m.StartedAt
				}
				break
			}
		}
	}
	return best
}
