// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprisetest

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
)

func (s *Service) registerAuthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/info", s.handleInfo)
	mux.HandleFunc("POST /api/v1/session", s.handleSignIn)
	mux.HandleFunc("POST /api/v1/session/refresh", s.handleRefresh)
	mux.HandleFunc("DELETE /api/v1/session", s.handleSignOut)
	mux.HandleFunc("GET /api/v1/models", s.handleModels)
	mux.HandleFunc("GET /api/v1/terms", s.handleGetTerms)
	mux.HandleFunc("POST /api/v1/terms/accept", s.handleAcceptTerms)
	mux.HandleFunc("GET /api/v1/usage", s.handleUsage)
	mux.HandleFunc("GET /api/v1/notices", s.handleGetNotices)
	mux.HandleFunc("PUT /api/v1/notices", s.handlePutNotices)
}

func (s *Service) handleInfo(w http.ResponseWriter, r *http.Request) {
	_, _ = fmt.Fprintf(w, `{"name":"Acme Assist","version":"1.0.0","oidc":{"issuer":%q,"client_id":"console",
			"desktop":{"client_id":"desktop","client_secret":"d-secret"},"device":{"client_id":"device","client_secret":"v-secret"}},
			"session_hours":12,"capabilities":["gateway","jobs","branding"],"catalog_keys":{%q:%q}}`,
		s.issuer, s.KeyID, base64.StdEncoding.EncodeToString(s.Key.Public().(ed25519.PublicKey)))
}

func (s *Service) handleSignIn(w http.ResponseWriter, r *http.Request) {
	var in struct{ IDToken, Client string }
	_ = json.NewDecoder(r.Body).Decode(&struct {
		IDToken *string `json:"id_token"`
		Client  *string `json:"client"`
	}{&in.IDToken, &in.Client})
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if in.IDToken != "id-for-desktop" && in.IDToken != "id-for-device" {
		refuse(w, http.StatusUnauthorized, "unauthenticated", "The sign-in couldn't be checked.")
		return
	}
	s.SignIns = append(s.SignIns, in.Client)
	if s.Tokenless {
		_, _ = w.Write([]byte(`{"person":{"id":"p1"}}`))
		return
	}
	s.issueSession(w, fmt.Sprintf("s%d", len(s.SignIns)))
}

func (s *Service) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RefreshToken string `json:"refresh_token"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if s.Offline {
		refuse(w, http.StatusServiceUnavailable, "unavailable", "")
		return
	}
	s.Refreshes++
	session, ok := s.sessions[in.RefreshToken]
	if !ok || s.Ended[session] || session == "" {
		refuse(w, http.StatusUnauthorized, "unauthenticated", "Sign in again.")
		return
	}
	s.sessions[in.RefreshToken] = ""
	s.issueSession(w, session)
}

func (s *Service) handleSignOut(w http.ResponseWriter, r *http.Request) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	session, ok := s.Access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok || s.Ended[session] {
		refuse(w, http.StatusUnauthorized, "unauthenticated", "Sign in again.")
		return
	}
	s.Ended[session] = true
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleModels(w http.ResponseWriter, r *http.Request) {
	s.Mu.Lock()
	_, ok := s.Access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	s.ModelCalls++
	s.Mu.Unlock()
	if !ok {
		refuse(w, http.StatusUnauthorized, "unauthenticated", "Sign in again.")
		return
	}
	if s.ModelsFail {
		refuse(w, http.StatusForbidden, "terms_required", "Accept the terms.")
		return
	}
	w.Header().Set("ETag", `"v1"`)
	if r.Header.Get("If-None-Match") == `"v1"` {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write([]byte(`{"object":"list","data":[
			{"id":"fast","display_name":"Fast","vendor":"google","api":"responses","price":{"input_per_mtok":0.75,"output_per_mtok":3.75}},
			{"id":"smart","display_name":"Smart","vendor":"anthropic","api":"messages","default":true,"max_output_tokens":32000,
			 "capabilities":{"tools":true,"images":true,"thinking":true,"context":200000}}]}`))
}

func (s *Service) handleGetTerms(w http.ResponseWriter, r *http.Request) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	session, ok := s.Access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		refuse(w, http.StatusUnauthorized, "unauthenticated", "Sign in first.")
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"version":  s.Version,
		"accepted": s.Version == "" || s.accepts[session+s.Version],
		"text":     "Be kind.",
		"url":      "",
	})
}

func (s *Service) handleAcceptTerms(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Version string `json:"version"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	s.Mu.Lock()
	defer s.Mu.Unlock()
	session, ok := s.Access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	switch {
	case !ok:
		refuse(w, http.StatusUnauthorized, "unauthenticated", "Sign in first.")
	case in.Version != s.Version:
		refuse(w, http.StatusConflict, "conflict", "That isn't the version of the terms in force: fetch it again.")
	default:
		s.accepts[session+in.Version] = true
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Service) handleUsage(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	u := s.Usage
	if u == nil {
		u = map[string]any{"today": map[string]any{}, "month": map[string]any{}, "limits": []any{}, "rate_limits": []any{}, "prompt_logs": false}
	}
	_ = json.NewEncoder(w).Encode(u)
}

func (s *Service) handleGetNotices(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	n := s.Notices
	if n == nil {
		n = map[string]any{"email": true, "webhook": "", "every_run": false}
	}
	out := maps.Clone(n)
	out["email_available"] = true
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Service) handlePutNotices(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	if hook, _ := in["webhook"].(string); hook != "" && !strings.HasPrefix(hook, "https://") {
		refuse(w, http.StatusBadRequest, "bad_request", "a webhook is an https:// address")
		return
	}
	s.Mu.Lock()
	s.Notices = in
	s.Mu.Unlock()
	out := maps.Clone(in)
	out["email_available"] = true
	_ = json.NewEncoder(w).Encode(out)
}
