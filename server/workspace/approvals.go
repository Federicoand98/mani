package workspace

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/Federicoand98/mani/app"
)

// handleListApprovals: GET /api/approvals, the asks parked by the daemons of
// this process (M6-2).
func (s *Server) handleListApprovals(w http.ResponseWriter, _ *http.Request) {
	out := ApprovalList{Approvals: []Approval{}}
	for _, a := range s.daemons.approvals.Pending() {
		path := a.Manifest // the hosted daemons give it relative to the folder
		if filepath.IsAbs(path) {
			if rel, err := filepath.Rel(s.opt.Dir, path); err == nil {
				path = rel
			}
		}
		path = filepath.ToSlash(path)
		name := a.Agent
		if name == "" && path != "" {
			name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		}
		out.Approvals = append(out.Approvals, Approval{ID: a.ID, Agent: name, Path: path, RunID: a.RunID, Acting: a.Acting, Caller: a.Caller,
			Tool: a.Tool, Risk: a.Risk, Preview: a.Preview, Expires: stamp(a.Expires)})
	}
	writeJSON(w, http.StatusOK, out)
}

// handleDecideApproval: POST /api/approvals/{id}, allow or deny that one call
// (M6-9). 409 when it is no longer waiting: decided, expired or unknown.
func (s *Server) handleDecideApproval(w http.ResponseWriter, r *http.Request) {
	var body ApprovalDecision
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var d app.Decision
	switch body.Decision {
	case "allow":
		d = app.AllowOnce
	case "deny":
		d = app.Deny
	default:
		writeError(w, http.StatusBadRequest, `decision must be "allow" or "deny"`)
		return
	}
	err := s.daemons.approvals.Decide(r.PathValue("id"), d)
	switch {
	case errors.Is(err, app.ErrNotPending):
		writeError(w, http.StatusConflict, "the request is no longer waiting: decided or expired")
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
