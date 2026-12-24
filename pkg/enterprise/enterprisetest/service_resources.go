// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprisetest

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/agentpkg"
)

const errNoConnector = "There's no such connector."

func (s *Service) registerResourceRoutes(mux *http.ServeMux) {
	// The organization's shared connectors (spec_053 EN-70 to EN-74).
	mux.HandleFunc("GET /api/v1/connectors", s.handleListConnectors)
	mux.HandleFunc("GET /api/v1/connectors/consent", s.handleGetConsent)
	mux.HandleFunc("DELETE /api/v1/connectors/consent", s.handleDeleteConsent)
	mux.HandleFunc("/api/v1/mcp/{name}", s.handleSharedMCP)
	mux.HandleFunc("/api/v1/apis/{name}/{path...}", s.handleSharedAPI)
	mux.HandleFunc("GET /api/v1/databases/{name}/schema", s.handleDatabaseSchema)
	mux.HandleFunc("POST /api/v1/databases/{name}/query", s.handleDatabaseQuery)

	// Personal library, runs, submissions, and receipts (EN-92 to EN-95).
	mux.HandleFunc("GET /api/v1/me/library", s.handleListPersonal)
	mux.HandleFunc("/api/v1/me/library/{kind}/{name}", s.handlePersonalItem)
	mux.HandleFunc("POST /api/v1/me/runs", s.handleReportRun)
	mux.HandleFunc("POST /api/v1/me/library/{kind}/{name}/share", s.handleSharePersonal)
	mux.HandleFunc("GET /api/v1/me/submissions", s.handleSubmissions)
	mux.HandleFunc("POST /api/v1/me/receipts", s.handleReceipts)

	// Asset registry (EN-96, PK-16).
	mux.HandleFunc("GET /api/v1/registry/search", s.handleRegistrySearch)
	mux.HandleFunc("GET /api/v1/registry/{kind}/{name}/{range}", s.handleRegistryGet)
	mux.HandleFunc("POST /api/v1/registry/{kind}/{name}", s.handleRegistryPublish)
}

func (s *Service) handleListConnectors(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if s.Shared == nil {
		refuse(w, http.StatusNotFound, "not_found", "Not here.")
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"connectors": s.Shared})
}

// sharedOne says whether the connector the path names is one the
// person may use, refusing it as the policy does when not; s.Mu held.
func (s *Service) sharedOne(w http.ResponseWriter, r *http.Request) bool {
	for _, c := range s.Shared {
		if c["name"] == r.PathValue("name") {
			return true
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":       "not_allowed",
		"message":    "your organization doesn't let you use " + r.PathValue("name") + " (the organization's policy decides it)",
		"decided_by": "the organization's policy",
	})
	return false
}

func (s *Service) handleGetConsent(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if s.ConsentURL == "" {
		refuse(w, http.StatusNotFound, "not_available", "This service can't query as each person.")
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"url": s.ConsentURL, "consented": s.Consented})
}

func (s *Service) handleDeleteConsent(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	s.Consented = false
	s.Mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleSharedMCP(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	h := s.SharedMCP[r.PathValue("name")]
	s.Mu.Unlock()
	if h == nil {
		refuse(w, http.StatusNotFound, "not_found", errNoConnector)
		return
	}
	h.ServeHTTP(w, r)
}

func (s *Service) handleSharedAPI(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	h := s.SharedAPIs[r.PathValue("name")]
	s.Mu.Unlock()
	if h == nil {
		refuse(w, http.StatusNotFound, "not_found", errNoConnector)
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/" + r.PathValue("path")
	h.ServeHTTP(w, r2)
}

func (s *Service) handleDatabaseSchema(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if !s.sharedOne(w, r) {
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"tables": s.SharedTables[r.PathValue("name")]})
}

func (s *Service) handleDatabaseQuery(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if !s.sharedOne(w, r) {
		return
	}
	var in struct {
		Statement string `json:"statement"`
		MaxRows   int    `json:"max_rows"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	s.SharedAsked = append(s.SharedAsked, r.PathValue("name")+": "+in.Statement)
	t, ok := s.SharedResults[in.Statement]
	if !ok {
		refuse(w, http.StatusUnprocessableEntity, "query_failed", "ERROR: relation does not exist")
		return
	}
	_ = json.NewEncoder(w).Encode(t)
}

// requirePersonal checks the sign-in and personal library availability,
// holding s.Mu when it returns true.
func (s *Service) requirePersonal(w http.ResponseWriter, r *http.Request) bool {
	if !s.signedIn(w, r) {
		return false
	}
	s.Mu.Lock()
	if s.Personal == nil {
		s.Mu.Unlock()
		refuse(w, http.StatusNotFound, "not_found", "Not here.")
		return false
	}
	return true
}

func personalAssetView(key string, a *PersonalAsset, files bool) map[string]any {
	kind, name, _ := strings.Cut(key, "/")
	out := map[string]any{"kind": kind, "name": name, "revision": a.Revision, "sha256": agentpkg.Digest(a.Files), "changed_at": time.Now()}
	if files {
		out["files"] = a.Files
	}
	return out
}

func (s *Service) handleListPersonal(w http.ResponseWriter, r *http.Request) {
	if !s.requirePersonal(w, r) {
		return
	}
	defer s.Mu.Unlock()
	items := []map[string]any{}
	for k, a := range s.Personal {
		items = append(items, personalAssetView(k, a, false))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "allowed": s.PersonalAllowed})
}

func (s *Service) handlePersonalItem(w http.ResponseWriter, r *http.Request) {
	if !s.requirePersonal(w, r) {
		return
	}
	defer s.Mu.Unlock()
	key := r.PathValue("kind") + "/" + r.PathValue("name")
	switch r.Method {
	case http.MethodGet:
		s.handleGetPersonal(w, key)
	case http.MethodPut:
		s.handlePutPersonal(w, r, key)
	case http.MethodDelete:
		s.handleDeletePersonal(w, r, key)
	}
}

func (s *Service) handleGetPersonal(w http.ResponseWriter, key string) {
	a := s.Personal[key]
	if a == nil {
		refuse(w, http.StatusNotFound, "not_found", "No such asset.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(personalAssetView(key, a, true))
}

func (s *Service) handlePutPersonal(w http.ResponseWriter, r *http.Request, key string) {
	var in struct {
		Files map[string]string `json:"files"`
		Base  int               `json:"base"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		refuse(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !s.PersonalAllowed[r.PathValue("kind")] {
		refuse(w, http.StatusForbidden, "personal_off", "Not kept.")
		return
	}
	if r.PathValue("name") == "unwritable" {
		refuse(w, http.StatusInternalServerError, "internal", "Something went wrong.")
		return
	}
	if r.PathValue("name") == "unreadable" || len(in.Files) == 0 {
		refuse(w, http.StatusUnprocessableEntity, "invalid", "It doesn't read.")
		return
	}
	cur := 0
	if a := s.Personal[key]; a != nil {
		cur = a.Revision
	}
	if cur != in.Base {
		refuse(w, http.StatusConflict, "conflict", "changed elsewhere")
		return
	}
	s.Personal[key] = &PersonalAsset{Revision: cur + 1, Files: in.Files}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(personalAssetView(key, s.Personal[key], false))
}

func (s *Service) handleDeletePersonal(w http.ResponseWriter, r *http.Request, key string) {
	a := s.Personal[key]
	if a == nil {
		refuse(w, http.StatusNotFound, "not_found", "No such asset.")
		return
	}
	if r.URL.Query().Get("base") != strconv.Itoa(a.Revision) {
		refuse(w, http.StatusConflict, "conflict", "changed elsewhere")
		return
	}
	delete(s.Personal, key)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleReportRun(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	var run map[string]any
	_ = json.NewDecoder(r.Body).Decode(&run)
	s.Mu.Lock()
	s.Reported = append(s.Reported, run)
	s.Mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleSharePersonal(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	var in struct {
		Files map[string]string `json:"files"`
		Note  string            `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if s.ShareRefusal != "" {
		refuse(w, http.StatusConflict, s.ShareRefusal, "Refused: "+s.ShareRefusal)
		return
	}
	sub := map[string]any{
		"id": len(s.Submissions) + 1, "kind": r.PathValue("kind"), "name": r.PathValue("name"),
		"note": in.Note, "state": "judging", "verdicts": []any{},
		"reason": "", "created_at": time.Now(), "files": len(in.Files),
	}
	s.Submissions = append([]map[string]any{sub}, s.Submissions...)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(sub)
}

func (s *Service) handleSubmissions(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"submissions": append([]map[string]any{}, s.Submissions...)})
}

func (s *Service) handleReceipts(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	var rec map[string]any
	if err := json.NewDecoder(r.Body).Decode(&rec); err != nil {
		refuse(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	s.Mu.Lock()
	s.Receipts = append(s.Receipts, rec)
	s.Mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) registryCaller(w http.ResponseWriter, r *http.Request) bool {
	s.Mu.Lock()
	tok := s.RegistryToken
	s.Mu.Unlock()
	if tok != "" && r.Header.Get("Authorization") == "Bearer "+tok {
		return true
	}
	return s.signedIn(w, r)
}

func (s *Service) handleRegistrySearch(w http.ResponseWriter, r *http.Request) {
	if !s.registryCaller(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	q, kind := strings.ToLower(r.URL.Query().Get("q")), r.URL.Query().Get("kind")
	out := []map[string]any{}
	for key, a := range s.Registry {
		k, name, _ := strings.Cut(key, "/")
		if (kind != "" && k != kind) || !strings.Contains(strings.ToLower(name+" "+a.Description), q) {
			continue
		}
		out = append(out, map[string]any{
			"kind": k, "name": name, "version": a.Version, "description": a.Description, "state": "available",
			"uri":  "blitz://" + strings.TrimPrefix(s.URL, "http://") + "/" + key + "@" + a.Version,
			"tags": a.Tags, "lifecycle": a.Lifecycle,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"assets": out})
}

func (s *Service) handleRegistryGet(w http.ResponseWriter, r *http.Request) {
	if !s.registryCaller(w, r) {
		return
	}
	s.Mu.Lock()
	a, ok := s.Registry[r.PathValue("kind")+"/"+r.PathValue("name")]
	s.Mu.Unlock()
	if !ok {
		refuse(w, http.StatusNotFound, "not_found", "The registry has no such asset for you.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"version": a.Version, "files": a.Files, "sha256": agentpkg.Digest(a.Files)})
}

func (s *Service) handleRegistryPublish(w http.ResponseWriter, r *http.Request) {
	if !s.registryCaller(w, r) {
		return
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	in["kind"], in["name"] = r.PathValue("kind"), r.PathValue("name")
	s.Mu.Lock()
	s.Published = append(s.Published, in)
	s.Mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.PathValue("name") == "tested" { // one evals test: published once they pass
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"evaluating": map[string]any{"id": "run-1", "state": "queued"}})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"version": "1.0.0", "uri": "blitz://x/" + r.PathValue("kind") + "/" + r.PathValue("name") + "@1.0.0"})
}
