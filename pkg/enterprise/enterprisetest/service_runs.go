// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprisetest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/retail-cortex/blitz/pkg/urn"
)

const (
	errInvalidRunSecret = "That isn't this run's secret, or the run is over."
	errNoResource       = "There's no such resource."
)

func (s *Service) registerRunRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/runs/{id}/token", s.handleRunToken)
	mux.HandleFunc("POST /api/v1/runs/{id}/end", s.handleRunEnd)
	mux.HandleFunc("PUT /api/v1/runs/{id}/artifacts/{path...}", s.handlePutArtifact)
	mux.HandleFunc("GET /api/v1/resources/{urn...}", s.handleResource)
}

func (s *Service) requireRun(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	var in map[string]any
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		refuse(w, http.StatusBadRequest, "bad_request", errInvalidJSON)
		return nil, false
	}
	id := r.PathValue("id")
	if secret, ok := s.Runs[id]; !ok || secret == "" || in["secret"] != secret {
		refuse(w, http.StatusUnauthorized, "unauthenticated", errInvalidRunSecret)
		return nil, false
	}
	return in, true
}

func (s *Service) handleRunToken(w http.ResponseWriter, r *http.Request) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if _, ok := s.requireRun(w, r); !ok {
		return
	}
	s.n++
	if s.Tokenless {
		_ = json.NewEncoder(w).Encode(map[string]any{"expires_in": s.ExpiresIn})
		return
	}
	access := fmt.Sprintf("at-%d", s.n)
	s.Access[access] = "run:" + r.PathValue("id")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "expires_in": s.ExpiresIn})
}

func (s *Service) handleRunEnd(w http.ResponseWriter, r *http.Request) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	in, ok := s.requireRun(w, r)
	if !ok {
		return
	}
	switch in["status"] {
	case "succeeded", "failed", "stopped":
	case "paused": // waiting for its owner's answer, saying for what
		if in["pending"] == nil || in["session"] == "" || in["session"] == nil {
			refuse(w, http.StatusBadRequest, "bad_request", "A paused run says what it asks for and its session.")
			return
		}
	default:
		refuse(w, http.StatusBadRequest, "bad_request", "A run ends succeeded, failed, stopped or paused.")
		return
	}
	delete(in, "secret")
	if s.Ends == nil {
		s.Ends = map[string]map[string]any{}
	}
	id := r.PathValue("id")
	s.Ends[id] = in
	s.Runs[id] = ""
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handlePutArtifact(w http.ResponseWriter, r *http.Request) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	id := r.PathValue("id")
	if secret, ok := s.Runs[id]; !ok || secret == "" || r.Header.Get("Blitz-Run-Secret") != secret {
		refuse(w, http.StatusUnauthorized, "unauthenticated", errInvalidRunSecret)
		return
	}
	if s.KeepRefused {
		refuse(w, http.StatusNotImplemented, "no_store", "This service keeps no artifacts.")
		return
	}
	body, _ := io.ReadAll(r.Body)
	if s.Kept == nil {
		s.Kept = map[string]map[string]Artifact{}
	}
	if s.Kept[id] == nil {
		s.Kept[id] = map[string]Artifact{}
	}
	limit := cmp.Or(s.MaxRunFiles, 1000)
	if _, again := s.Kept[id][r.PathValue("path")]; !again && len(s.Kept[id]) >= limit {
		refuse(w, http.StatusRequestEntityTooLarge, "too_many", fmt.Sprintf("A run keeps at most %d files.", limit))
		return
	}
	s.Kept[id][r.PathValue("path")] = Artifact{MediaType: r.Header.Get("Content-Type"), Body: string(body)}
	w.WriteHeader(http.StatusCreated)
}

func (s *Service) handleResource(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	name := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1/resources/")
	s.keptFiles(name)
	switch q := r.URL.Query(); {
	case q.Has("content"):
		s.serveResourceContent(w, name)
	case q.Has("children"):
		s.serveResourceChildren(w, name, q.Get("next"))
	default:
		refuse(w, http.StatusBadRequest, "bad_request", "Ask for children or content.")
	}
}

func (s *Service) serveResourceContent(w http.ResponseWriter, name string) {
	body, ok := s.Contents[name]
	if !ok {
		refuse(w, http.StatusNotFound, "not_found", errNoResource)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = io.WriteString(w, body)
}

func (s *Service) serveResourceChildren(w http.ResponseWriter, name, next string) {
	files, ok := s.Files[name]
	if !ok {
		refuse(w, http.StatusNotFound, "not_found", errNoResource)
		return
	}
	// Two at a time, to page.
	from, _ := strconv.Atoi(next)
	from = min(from, len(files))
	to := min(from+2, len(files))
	out := map[string]any{"items": append([]File{}, files[from:to]...)}
	if to < len(files) {
		out["next"] = strconv.Itoa(to)
	}
	_ = json.NewEncoder(w).Encode(out)
}

// keptFiles adds what a run kept (Kept) under its artifacts' name to Files
// and Contents, as the service serves them back; s.Mu is held.
func (s *Service) keptFiles(name string) {
	n, err := urn.Parse(name)
	if err != nil || n.Kind != urn.Artifacts || len(n.IDs) != 3 {
		return
	}
	set, _ := urn.New(urn.Artifacts, n.IDs...)
	for path, a := range s.Kept[n.IDs[2]] {
		f, err := set.File(path)
		if err != nil {
			continue
		}
		if s.Files == nil {
			s.Files = map[string][]File{}
		}
		if s.Contents == nil {
			s.Contents = map[string]string{}
		}
		if _, ok := s.Contents[f.String()]; !ok {
			s.Files[set.String()] = append(s.Files[set.String()], File{URN: f.String(), Kind: "artifacts", Title: path, MediaType: a.MediaType, Size: int64(len(a.Body))})
		}
		s.Contents[f.String()] = a.Body
	}
}
