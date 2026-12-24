// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprisetest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/retail-cortex/blitz/pkg/jobspec"
)

func (s *Service) registerJobRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/jobs", s.handleListJobs)
	// Read a workspace's main now, as the service does: its WORKER.md files
	// with runs_on: service become jobs; the others are said, with why.
	mux.HandleFunc("POST /api/v1/workspaces/{handle}/jobs/read", s.handleReadWorkspaceJobs)
	mux.HandleFunc("GET /api/v1/runs", s.handleListGoingRuns)
	mux.HandleFunc("GET /api/v1/runs/pending", s.handlePendingRuns)
	mux.HandleFunc("POST /api/v1/runs/{id}/answer", s.handleAnswerRun)
	mux.HandleFunc("GET /api/v1/runs/watch", s.handleWatchRuns)
	mux.HandleFunc("GET /api/v1/jobs/{id}/runs", s.handleJobRuns)
	mux.HandleFunc("POST /api/v1/jobs/{id}/run", s.handleRunJobNow)
	mux.HandleFunc("POST /api/v1/jobs/{id}/runs/{run}/merged", s.handleJobRunMerged)
	mux.HandleFunc("PUT /api/v1/jobs/{id}/enabled", s.handleSetJobEnabled)
}

// requireJobs checks the sign-in, then takes s.Mu (held when it answers true).
func (s *Service) requireJobs(w http.ResponseWriter, r *http.Request) bool {
	if !s.signedIn(w, r) {
		return false
	}
	s.Mu.Lock()
	if s.JobsRefused {
		s.Mu.Unlock()
		refuse(w, http.StatusNotFound, "feature_off", "This service's license doesn't carry jobs.")
		return false
	}
	return true
}

func (s *Service) findJob(w http.ResponseWriter, r *http.Request) (int, bool) {
	for i, j := range s.ServiceJobs {
		if j.ID == r.PathValue("id") {
			return i, true
		}
	}
	refuse(w, http.StatusNotFound, "not_found", "There's no such job.")
	return 0, false
}

func (s *Service) handleListJobs(w http.ResponseWriter, r *http.Request) {
	if !s.requireJobs(w, r) {
		return
	}
	defer s.Mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"jobs": append([]ServiceJob{}, s.ServiceJobs...)})
}

func (s *Service) handleReadWorkspaceJobs(w http.ResponseWriter, r *http.Request) {
	if !s.requireJobs(w, r) {
		return
	}
	defer s.Mu.Unlock()
	handle := r.PathValue("handle")
	if _, ok := s.Workspaces[handle]; !ok {
		refuse(w, http.StatusNotFound, "not_found", "There's no such workspace.")
		return
	}
	files, err := mainJobs(s.Repo(handle))
	if err != nil {
		refuse(w, http.StatusBadGateway, "unreadable", "The service couldn't read the workspace's main: "+err.Error())
		return
	}
	s.Reads = append(s.Reads, handle)
	out, unrun := s.applyWorkspaceJobs(handle, files)
	_ = json.NewEncoder(w).Encode(map[string]any{"jobs": out, "skipped": unrun})
}

func (s *Service) applyWorkspaceJobs(handle string, files map[string][]byte) ([]ServiceJob, map[string]string) {
	unrun := map[string]string{}
	for name, data := range files {
		spec, err := jobspec.Parse(data)
		switch {
		case err != nil:
			unrun[name] = "its WORKER.md doesn't read: " + err.Error()
			continue
		case spec.RunsOn != jobspec.Service:
			unrun[name] = "its WORKER.md doesn't say runs_on: service, so it runs on people's computers"
			continue
		}
		if !slices.ContainsFunc(s.ServiceJobs, func(j ServiceJob) bool { return j.Workspace == handle && j.Name == name }) {
			id := "job-" + name
			s.ServiceJobs = append(s.ServiceJobs, ServiceJob{ID: id, URN: "urn:blitz:jobs:" + id, Workspace: handle, Name: name, Schedule: spec.Schedule, Enabled: true})
		}
	}
	out := []ServiceJob{}
	for _, j := range s.ServiceJobs {
		if j.Workspace == handle {
			out = append(out, j)
		}
	}
	return out, unrun
}

func (s *Service) handleListGoingRuns(w http.ResponseWriter, r *http.Request) {
	if !s.requireJobs(w, r) {
		return
	}
	defer s.Mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"runs": append([]GoingRun{}, s.Going...)})
}

func (s *Service) handlePendingRuns(w http.ResponseWriter, r *http.Request) {
	if !s.requireJobs(w, r) {
		return
	}
	defer s.Mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"runs": append([]GoingRun{}, s.Waiting...)})
}

func (s *Service) handleAnswerRun(w http.ResponseWriter, r *http.Request) {
	if !s.requireJobs(w, r) {
		return
	}
	defer s.Mu.Unlock()
	var in map[string]any
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in["approve"] == nil {
		refuse(w, http.StatusBadRequest, "bad_request", `Send {"approve": true or false, "note": "…"}.`)
		return
	}
	for i, g := range s.Waiting {
		if g.ID == r.PathValue("id") {
			s.Waiting = append(s.Waiting[:i:i], s.Waiting[i+1:]...)
			if s.Answers == nil {
				s.Answers = map[string]map[string]any{}
			}
			s.Answers[g.ID] = in
			g.ServiceRun.Status, g.ServiceRun.Pending = "running", nil
			_ = json.NewEncoder(w).Encode(g.ServiceRun)
			return
		}
	}
	refuse(w, http.StatusConflict, "answered", "That run isn't waiting for an answer.")
}

func (s *Service) handleWatchRuns(w http.ResponseWriter, r *http.Request) {
	if !s.requireJobs(w, r) {
		return
	}
	s.Mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = w.Write([]byte(": watching\n\n"))
	w.(http.Flusher).Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.quit:
			return
		case <-s.EndRunStreams:
			return
		case c := <-s.RunChanges:
			data, _ := json.Marshal(c)
			fmt.Fprintf(w, "event: run\ndata: %s\n\n", data)
			w.(http.Flusher).Flush()
		}
	}
}

func (s *Service) handleJobRuns(w http.ResponseWriter, r *http.Request) {
	if !s.requireJobs(w, r) {
		return
	}
	defer s.Mu.Unlock()
	if _, ok := s.findJob(w, r); ok {
		_ = json.NewEncoder(w).Encode(map[string]any{"runs": append([]ServiceRun{}, s.ServiceRuns[r.PathValue("id")]...)})
	}
}

func (s *Service) handleRunJobNow(w http.ResponseWriter, r *http.Request) {
	if !s.requireJobs(w, r) {
		return
	}
	defer s.Mu.Unlock()
	if _, ok := s.findJob(w, r); !ok {
		return
	}
	s.n++
	run := ServiceRun{ID: fmt.Sprintf("run-%d", s.n), Trigger: "now", Status: "running", Created: time.Now()}
	if s.ServiceRuns == nil {
		s.ServiceRuns = map[string][]ServiceRun{}
	}
	id := r.PathValue("id")
	s.ServiceRuns[id] = append([]ServiceRun{run}, s.ServiceRuns[id]...)
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(run)
}

func (s *Service) handleJobRunMerged(w http.ResponseWriter, r *http.Request) {
	if !s.requireJobs(w, r) {
		return
	}
	defer s.Mu.Unlock()
	if _, ok := s.findJob(w, r); !ok {
		return
	}
	runs := s.ServiceRuns[r.PathValue("id")]
	for i := range runs {
		if runs[i].ID == r.PathValue("run") && runs[i].Branch != "" {
			runs[i].Merged, runs[i].MergeNote = true, ""
			_ = json.NewEncoder(w).Encode(runs[i])
			return
		}
	}
	refuse(w, http.StatusNotFound, "not_found", "That job has no such run with changes.")
}

func (s *Service) handleSetJobEnabled(w http.ResponseWriter, r *http.Request) {
	if !s.requireJobs(w, r) {
		return
	}
	defer s.Mu.Unlock()
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Enabled == nil {
		refuse(w, http.StatusBadRequest, "bad_request", errInvalidJSON)
		return
	}
	if i, ok := s.findJob(w, r); ok {
		s.ServiceJobs[i].Enabled = *in.Enabled
		w.WriteHeader(http.StatusNoContent)
	}
}
