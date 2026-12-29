// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pluginindex

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/retail-cortex/blitz/pkg/engine/graph"
	"github.com/retail-cortex/blitz/pkg/engine/search"
	"github.com/retail-cortex/blitz/pkg/urn"
)

var (
	errNamespaceForbidden = errors.New("namespace outside lease URN prefix")
	errBadRequest         = errors.New("bad request")
)

// BrokerSearchDoc extends search.PushDoc with optional client-supplied URN or
// namespace assertions validated against the lease prefix (Implements: PIDX-12).
type BrokerSearchDoc struct {
	search.PushDoc
	Namespace string `json:"namespace,omitempty"`
	URN       string `json:"urn,omitempty"`
}

// SearchUpsertRequest is the JSON payload for POST /v1/search/upsert
// (Implements: PIDX-12).
type SearchUpsertRequest struct {
	Namespace string            `json:"namespace,omitempty"`
	Docs      []BrokerSearchDoc `json:"docs"`
}

// SearchDeleteRequest is the JSON payload for POST /v1/search/delete
// (Implements: PIDX-12).
type SearchDeleteRequest struct {
	Namespace string   `json:"namespace,omitempty"`
	Source    string   `json:"source,omitempty"`
	Refs      []string `json:"refs"`
}

// SearchQueryRequest is the JSON payload for POST /v1/search/query
// (Implements: PIDX-12).
type SearchQueryRequest struct {
	Namespace string   `json:"namespace,omitempty"`
	Query     string   `json:"query,omitempty"`
	Text      string   `json:"text,omitempty"`
	Sources   []string `json:"sources,omitempty"`
	Limit     int      `json:"limit,omitempty"`
	Mode      string   `json:"mode,omitempty"`
	Hidden    bool     `json:"hidden,omitempty"`
	Folder    string   `json:"folder,omitempty"`
}

// SearchQueryResponse is the JSON response for POST /v1/search/query
// (Implements: PIDX-12).
type SearchQueryResponse struct {
	Namespace string       `json:"namespace"`
	Hits      []search.Hit `json:"hits"`
}

type routePolicy struct {
	method      string
	needSearch  bool
	needGraph   bool
	needRead    bool
	needWrite   bool
	pinnedLease string
}

func (b *Broker) newMux(pinnedLeaseID string) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/search/upsert", b.wrap(routePolicy{method: http.MethodPost, needSearch: true, needWrite: true, pinnedLease: pinnedLeaseID}, b.handleSearchUpsert))
	mux.HandleFunc("/v1/search/delete", b.wrap(routePolicy{method: http.MethodPost, needSearch: true, needWrite: true, pinnedLease: pinnedLeaseID}, b.handleSearchDelete))
	mux.HandleFunc("/v1/search/query", b.wrap(routePolicy{method: http.MethodPost, needSearch: true, needRead: true, pinnedLease: pinnedLeaseID}, b.handleSearchQuery))
	mux.HandleFunc("/v1/search/status", b.wrap(routePolicy{method: http.MethodGet, needSearch: true, needRead: true, pinnedLease: pinnedLeaseID}, b.handleSearchStatus))
	mux.HandleFunc("/v1/graph/upsert", b.wrap(routePolicy{method: http.MethodPost, needGraph: true, needWrite: true, pinnedLease: pinnedLeaseID}, b.handleGraphUpsert))
	mux.HandleFunc("/v1/graph/delete", b.wrap(routePolicy{method: http.MethodPost, needGraph: true, needWrite: true, pinnedLease: pinnedLeaseID}, b.handleGraphDelete))
	mux.HandleFunc("/v1/graph/query", b.wrap(routePolicy{method: http.MethodPost, needGraph: true, needRead: true, pinnedLease: pinnedLeaseID}, b.handleGraphQuery))
	return mux
}

func (b *Broker) wrap(pol routePolicy, fn func(http.ResponseWriter, *http.Request, *activeLease)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")

		if r.Method != pol.method {
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", fmt.Sprintf("only %s is supported", pol.method))
			return
		}
		lease, ok := b.authenticate(r.Header.Get("Authorization"), pol.pinnedLease)
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "invalid_lease", "missing or invalid broker token")
			return
		}
		if !lease.limiter.allow(b.now()) {
			writeJSONError(w, http.StatusTooManyRequests, "rate_limited", "plugin index broker rate limit exceeded")
			return
		}
		if code, msg := checkLeasePolicy(pol, lease); code != "" {
			writeJSONError(w, http.StatusForbidden, code, msg)
			return
		}
		fn(w, r, lease)
	}
}

func checkLeasePolicy(pol routePolicy, lease *activeLease) (string, string) {
	switch {
	case pol.needSearch && !lease.allowSearch:
		return "search_not_allowed", fmt.Sprintf("plugin %q lease does not allow search access", lease.plugin)
	case pol.needGraph && !lease.allowGraph:
		return "graph_not_allowed", fmt.Sprintf("plugin %q lease does not allow graph access", lease.plugin)
	case pol.needRead && !lease.allowRead:
		return "read_not_allowed", fmt.Sprintf("plugin %q lease does not allow read access", lease.plugin)
	case pol.needWrite && !lease.allowWrite:
		return "write_not_allowed", fmt.Sprintf("plugin %q lease does not allow write access", lease.plugin)
	default:
		return "", ""
	}
}

func (b *Broker) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.ContentLength > b.maxReqBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("request body exceeds %d byte limit", b.maxReqBytes))
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, b.maxReqBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("request body exceeds %d byte limit", b.maxReqBytes))
			return false
		}
		writeJSONError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeJSONError(w, http.StatusBadRequest, "invalid_json", "unexpected trailing JSON data")
		return false
	}
	return true
}

func validateLeaseNamespace(lease *activeLease, raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	u, err := urn.Parse(s)
	if err != nil || !u.HasPrefix(lease.urnName) {
		return "", fmt.Errorf("%w: %q is outside %s", errNamespaceForbidden, raw, lease.urnPrefix)
	}
	if len(u.IDs) >= 2 {
		return u.IDs[1], nil
	}
	return "", nil
}

func validatePartitionNamespace(lease *activeLease, partition, raw string) error {
	part, err := validateLeaseNamespace(lease, raw)
	if err != nil {
		return err
	}
	if partition != "" && part != "" && part != partition {
		return fmt.Errorf("%w: %q targets partition %q, outside %q", errNamespaceForbidden, raw, part, partition)
	}
	return nil
}

func validateRefConfinement(lease *activeLease, ref string) error {
	return validatePartitionRef(lease, "", ref)
}

func validatePartitionRef(lease *activeLease, partition, ref string) error {
	s := strings.TrimSpace(ref)
	if !strings.HasPrefix(strings.ToLower(s), "urn:") {
		return nil
	}
	return validatePartitionNamespace(lease, partition, s)
}

func (b *Broker) handleSearchUpsert(w http.ResponseWriter, r *http.Request, lease *activeLease) {
	var req SearchUpsertRequest
	if !b.decodeJSON(w, r, &req) {
		return
	}
	partition, err := validateLeaseNamespace(lease, req.Namespace)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "namespace_forbidden", err.Error())
		return
	}
	docs, err := confineSearchDocs(lease, partition, req.Docs)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "namespace_forbidden", err.Error())
		return
	}
	stats, err := b.mgr.UpsertDocs(r.Context(), lease.plugin, docs)
	if err != nil {
		writeIndexError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func confineSearchDocs(lease *activeLease, partition string, raw []BrokerSearchDoc) ([]search.PushDoc, error) {
	docs := make([]search.PushDoc, 0, len(raw))
	for _, d := range raw {
		if err := validatePartitionNamespace(lease, partition, d.Namespace); err != nil {
			return nil, err
		}
		if err := validatePartitionNamespace(lease, partition, d.URN); err != nil {
			return nil, err
		}
		if err := validatePartitionRef(lease, partition, d.Ref); err != nil {
			return nil, err
		}
		pd := d.PushDoc
		if partition != "" {
			// Reject attempts to override a partition-scoped namespace with a
			// different document source (Implements: PIDX-12).
			if src := strings.TrimSpace(pd.Source); src != "" && src != partition {
				return nil, fmt.Errorf("%w: document source %q conflicts with namespace partition %q", errNamespaceForbidden, pd.Source, partition)
			}
			pd.Source = partition
		}
		docs = append(docs, pd)
	}
	return docs, nil
}

func (b *Broker) handleSearchDelete(w http.ResponseWriter, r *http.Request, lease *activeLease) {
	var req SearchDeleteRequest
	if !b.decodeJSON(w, r, &req) {
		return
	}
	partition, err := validateLeaseNamespace(lease, req.Namespace)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "namespace_forbidden", err.Error())
		return
	}
	if partition != "" {
		if src := strings.TrimSpace(req.Source); src != "" && src != partition {
			writeJSONError(w, http.StatusForbidden, "namespace_forbidden", fmt.Sprintf("delete source %q conflicts with namespace partition %q", req.Source, partition))
			return
		}
	}
	for _, ref := range req.Refs {
		if err := validatePartitionRef(lease, partition, ref); err != nil {
			writeJSONError(w, http.StatusForbidden, "namespace_forbidden", err.Error())
			return
		}
	}
	source := cmp.Or(strings.TrimSpace(req.Source), partition)
	if err := b.mgr.DeleteDocs(r.Context(), lease.plugin, source, req.Refs); err != nil {
		writeIndexError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": len(req.Refs)})
}

func (b *Broker) handleSearchQuery(w http.ResponseWriter, r *http.Request, lease *activeLease) {
	var req SearchQueryRequest
	if !b.decodeJSON(w, r, &req) {
		return
	}
	partition, err := validateLeaseNamespace(lease, req.Namespace)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "namespace_forbidden", err.Error())
		return
	}
	sources := req.Sources
	if partition != "" {
		for _, s := range sources {
			if st := strings.TrimSpace(s); st != "" && st != partition {
				writeJSONError(w, http.StatusForbidden, "namespace_forbidden", fmt.Sprintf("query source %q conflicts with namespace partition %q", s, partition))
				return
			}
		}
		sources = []string{partition}
	}
	text := cmp.Or(strings.TrimSpace(req.Query), strings.TrimSpace(req.Text))
	hits, err := b.mgr.Search(r.Context(), lease.plugin, search.Query{
		Text:    text,
		Sources: sources,
		Limit:   req.Limit,
		Mode:    req.Mode,
		Hidden:  req.Hidden,
		Folder:  req.Folder,
	})
	if err != nil {
		writeIndexError(w, err)
		return
	}
	if hits == nil {
		hits = []search.Hit{}
	}
	writeJSON(w, http.StatusOK, SearchQueryResponse{Namespace: lease.urnPrefix, Hits: hits})
}

func (b *Broker) handleSearchStatus(w http.ResponseWriter, r *http.Request, lease *activeLease) {
	if ns := r.URL.Query().Get("namespace"); ns != "" {
		if _, err := validateLeaseNamespace(lease, ns); err != nil {
			writeJSONError(w, http.StatusForbidden, "namespace_forbidden", err.Error())
			return
		}
	}
	st, err := b.mgr.Status(r.Context(), lease.plugin)
	if err != nil {
		writeIndexError(w, err)
		return
	}
	st.Dir = "" // never expose host filesystem paths to sandboxed plugins
	writeJSON(w, http.StatusOK, st)
}

func writeIndexError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errBadRequest),
		errors.Is(err, search.ErrInvalidRef),
		errors.Is(err, search.ErrUnknownMode),
		errors.Is(err, graph.ErrInvalidRef),
		errors.Is(err, graph.ErrInvalidNode),
		errors.Is(err, graph.ErrInvalidRelation):
		writeJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, search.ErrDocTooLarge):
		writeJSONError(w, http.StatusRequestEntityTooLarge, "document_too_large", err.Error())
	case errors.Is(err, search.ErrQuotaExceeded), errors.Is(err, graph.ErrQuotaExceeded):
		writeJSONError(w, http.StatusTooManyRequests, "quota_exceeded", err.Error())
	default:
		writeJSONError(w, http.StatusInternalServerError, "index_error", err.Error())
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{
		"error":             code,
		"error_description": msg,
	})
}
