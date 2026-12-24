// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprisetest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"sort"
)

func (s *Service) registerCatalogRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/branding", s.handleBranding)
	mux.HandleFunc("GET /api/v1/catalog", s.handleCatalog)
	mux.HandleFunc("GET /api/v1/catalog/files/{sha}", s.handleCatalogFile)
	mux.HandleFunc("GET /api/v1/catalog/watch", s.handleCatalogWatch)
	mux.HandleFunc("GET /api/v1/policy", s.handlePolicy)
	// The person's choice of an available library asset (the service's
	// spec_014_library LB-22): it switches the item in Policy["items"].
	mux.HandleFunc("PUT /api/v1/me/items/{kind}/{name}", s.handleSetItem)
}

func (s *Service) handleBranding(w http.ResponseWriter, r *http.Request) {
	s.Mu.Lock()
	br := s.Branding
	s.Mu.Unlock()
	if br == nil {
		refuse(w, http.StatusNotFound, "not_found", "The organization hasn't published branding.")
		return
	}
	env := seal(s.KeyID, s.signingKey(), br)
	sum := sha256.Sum256(env)
	etag := `"` + base64.RawURLEncoding.EncodeToString(sum[:9]) + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(env)
}

func (s *Service) handleCatalog(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if s.CatalogRemoved {
		refuse(w, http.StatusNotFound, "catalog_removed", "The organization's catalog is gone.")
		return
	}
	if s.Catalog == nil {
		refuse(w, http.StatusNotFound, "not_found", "The organization hasn't published a catalog yet.")
		return
	}
	m := s.catalogManifest()
	env := seal(s.KeyID, s.signingKey(), m)
	sum := sha256.Sum256(env)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(env)
}

func (s *Service) catalogManifest() map[string]any {
	paths := make([]string, 0, len(s.Catalog))
	for p := range s.Catalog {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var files []map[string]any
	for _, p := range paths {
		f := s.Catalog[p]
		sum := sha256.Sum256([]byte(f.Data))
		files = append(files, map[string]any{
			"kind": f.Kind, "name": f.Name, "path": p, "lock": f.Lock,
			"groups": f.Groups, "sha256": hex.EncodeToString(sum[:]), "size": len(f.Data),
		})
	}
	return map[string]any{"version": len(paths), "files": files, "policy": s.CatalogPolicy, "expires": s.CatalogExpiry}
}

func (s *Service) handleCatalogFile(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.FileCalls++
	for _, f := range s.Catalog {
		if sum := sha256.Sum256([]byte(f.Data)); hex.EncodeToString(sum[:]) == r.PathValue("sha") && !f.Missing {
			data := f.Data
			if f.Corrupt {
				data += "!"
			}
			_, _ = w.Write([]byte(data))
			return
		}
	}
	refuse(w, http.StatusNotFound, "not_found", "There's no such file in your catalog.")
}

func (s *Service) handleCatalogWatch(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = w.Write([]byte(": watching\n\n"))
	w.(http.Flusher).Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.quit:
			return
		case v, ok := <-s.Announce:
			if !ok {
				return
			}
			fmt.Fprintf(w, "event: catalog\ndata: {\"version\":%d}\n\n", v)
			w.(http.Flusher).Flush()
		}
	}
}

func (s *Service) handleSetItem(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	var in struct {
		On *bool `json:"on"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.On == nil {
		refuse(w, http.StatusBadRequest, "bad_request", "Send on.")
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	items, _ := s.Policy["items"].([]map[string]any)
	for _, it := range items {
		if it["kind"] != r.PathValue("kind") || it["name"] != r.PathValue("name") || it["state"] == "dependency" {
			continue
		}
		if it["state"] == "required" {
			refuse(w, http.StatusConflict, "required", "Your organization requires it: it can't be switched off.")
			return
		}
		it["on"] = *in.On
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(it)
		return
	}
	refuse(w, http.StatusNotFound, "not_found", "Your organization offers no such asset.")
}

func (s *Service) handlePolicy(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.PolicyCalls++
	if s.PolicyRefused != 0 {
		refuse(w, s.PolicyRefused, "refused", "Not for you.")
		return
	}
	if s.Policy == nil {
		refuse(w, http.StatusNotFound, "not_found", "Not here.")
		return
	}
	env := seal(s.KeyID, s.signingKey(), s.Policy)
	// As the service before its PO-20a: the ETag is of the content
	// without its expiry, so a renewed expiry alone is a 304.
	content := maps.Clone(s.Policy)
	delete(content, "expires")
	raw, _ := json.Marshal(content)
	sum := sha256.Sum256(raw)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(env)
}
