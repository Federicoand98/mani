package workspace

import (
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/journal"
	"github.com/Federicoand98/mani/manifest"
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
		sc := Schedule{Agent: name, Path: h.Agent, State: h.State, Error: h.Err, NeedsSignIn: h.SignIn,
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
// Either way the manifest gives when and what each trigger runs (M6.5-10).
func scheduleTriggers(h hostedStatus) []ScheduleTrigger {
	specs := map[string]manifest.TriggerSpec{}
	for _, t := range h.Triggers {
		specs[app.TriggerID(t)] = t
	}
	out := []ScheduleTrigger{}
	if h.Daemon != nil {
		for _, t := range h.Daemon.Triggers() {
			out = append(out, withSpec(ScheduleTrigger{ID: t.ID, Type: t.Type, Next: stamp(t.Next), Last: stamp(t.Last), Error: t.Err}, specs[t.ID]))
		}
		return out
	}
	for _, t := range h.Triggers {
		out = append(out, withSpec(ScheduleTrigger{ID: app.TriggerID(t), Type: t.Type}, t))
	}
	return out
}

func withSpec(st ScheduleTrigger, t manifest.TriggerSpec) ScheduleTrigger {
	st.Every, st.At, st.Addr, st.Prompt = t.Every, t.At, t.Addr, t.Prompt
	if t.Type == "webhook" {
		st.Path = t.HookPath()
	}
	return st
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

// scheduled resolves the {agent} of a schedules route to an agent with triggers.
func (s *Server) scheduled(w http.ResponseWriter, r *http.Request) (hostedStatus, bool) {
	rel := r.PathValue("agent")
	if _, err := s.resolve(rel, true); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return hostedStatus{}, false
	}
	h, ok := s.daemons.lookup(rel)
	if !ok {
		writeError(w, http.StatusNotFound, "no agent with run.triggers at "+rel)
	}
	return h, ok
}

// handlePauseSchedule: POST /api/schedules/{agent}/pause and /resume (M6-5).
func (s *Server) handlePauseSchedule(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h, ok := s.scheduled(w, r)
		if !ok {
			return
		}
		if err := s.daemons.setPaused(h.Agent, paused); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleRunSchedule: POST /api/schedules/{agent}/{trigger}/run, a task with
// source=manual in the agent's queue (M6-8).
func (s *Server) handleRunSchedule(w http.ResponseWriter, r *http.Request) {
	h, ok := s.scheduled(w, r)
	if !ok {
		return
	}
	if h.Daemon == nil {
		writeError(w, http.StatusConflict, "the agent is "+h.State+": its daemon is not running")
		return
	}
	err := h.Daemon.RunNow(r.PathValue("trigger"))
	switch {
	case errors.Is(err, app.ErrUnknownTrigger):
		writeError(w, http.StatusNotFound, err.Error())
	case err != nil: // a webhook without a prompt, or the queue failed
		writeError(w, http.StatusConflict, err.Error())
	default:
		w.WriteHeader(http.StatusAccepted)
	}
}
