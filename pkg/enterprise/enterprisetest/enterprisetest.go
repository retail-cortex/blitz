// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package enterprisetest has an identity provider and an organization's
// service for tests, as strict as the real ones (spec_053_enterprise
// EN-12): the provider checks PKCE, the client and its redirect, and
// keeps the device code pending once; the service rotates refresh
// tokens, ends a session whose spent one comes back, and serves the
// person's models with an ETag.
package enterprisetest

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const errInvalidJSON = "The request isn't the JSON expected."

// Service is the organization's service, as spec 053 EN-12 gives it: a
// refresh token is good once, and one used again ends its session.
type Service struct {
	*httptest.Server
	Mu        sync.Mutex
	issuer    string
	sessions  map[string]string // refresh token → session; "" when used
	Ended     map[string]bool
	Access    map[string]string // access token → session
	n         int
	ExpiresIn int
	Terms     string
	Refreshes int
	SignIns   []string // the client each sign-in named
	Offline   bool
	// ListDown makes listing the workspaces fail (503), as a service
	// that's slow or restarting does; set with Mu held.
	ListDown  bool
	Tokenless bool // a sign-in or a run's token answered without tokens
	// Key signs the branding; Branding is what it serves (none when nil),
	// and Terms the version in force, accepted or not, by person.
	Key      ed25519.PrivateKey
	KeyID    string
	Branding map[string]any
	Version  string
	accepts  map[string]bool
	// Forged signs the branding and catalog with a key the service
	// doesn't publish.
	Forged bool
	// Catalog is the catalog it serves, by path (none when nil): each
	// file's lock and contents, under CatalogPolicy; CatalogExpiry is what
	// it says the catalog's expiry is. Announce publishes a version on the
	// watch stream.
	Catalog map[string]CatalogFile
	// CatalogRemoved answers the catalog as a service that retired it
	// does (404 catalog_removed).
	CatalogRemoved bool
	CatalogPolicy  map[string]any
	CatalogExpiry  time.Time
	// Policy is what /api/v1/policy serves (404, as from a service before
	// it, when nil): the person's policy, why, rules and guardrails.
	Policy      map[string]any
	PolicyCalls int
	// PolicyRefused answers /api/v1/policy with this status (0: none).
	PolicyRefused int
	Announce      chan int
	FileCalls     int
	// Workspaces are the organization's workspaces, by handle, each a bare
	// repository in repos served through Git's smart HTTP at /git/, which
	// takes the access token as the password, as the service's proxy does.
	Workspaces map[string]Workspace
	repos      string
	// Pushes announces a push to a workspace, by handle, on its watch
	// stream.
	Pushes chan string
	// quit ends the watch streams when the service closes, as a real
	// one's do when it shuts down.
	quit       chan struct{}
	quitOnce   sync.Once
	ModelCalls int
	ModelsFail bool
	// Runs are jobs' runs, by ID, each with its secret: a token for the
	// secret is an access token as Ana; Ends are how they ended, as each
	// runner said (the secret is no good after).
	Runs map[string]string
	Ends map[string]map[string]any
	// Kept are the files each run kept, by run and path; KeepRefused
	// refuses them all, as a service without a store does.
	Kept        map[string]map[string]Artifact
	KeepRefused bool
	// MaxRunFiles is how many files the service keeps a run, a new one
	// past it refused (blitz-enterprise's jobs.MaxRunFiles, 1,000, when 0).
	MaxRunFiles int
	// ServiceJobs are the jobs the service runs (GET /api/v1/jobs);
	// ServiceRuns their runs, by job ID, newest first; Files the files
	// under each resource name, and Contents each file's, by its name.
	// A job run now gets a running run; JobsRefused refuses every jobs
	// call as a license without jobs does.
	ServiceJobs []ServiceJob
	// Reads are the workspaces whose main was read on request, in order
	// (POST /api/v1/workspaces/{handle}/jobs/read).
	Reads       []string
	ServiceRuns map[string][]ServiceRun
	Files       map[string][]File
	Contents    map[string]string
	JobsRefused bool
	// Going are the runs going now (GET /api/v1/runs); RunChanges are
	// sent, each as it comes, on every runs' stream.
	Going      []GoingRun
	RunChanges chan RunChange
	// EndRunStreams ends the runs' streams open now, as a service that
	// restarts does.
	EndRunStreams chan struct{}
	// Waiting are the runs paused for the person's answer; Answers each
	// answer given, by run.
	Waiting []GoingRun
	Answers map[string]map[string]any
	// Usage is GET /api/v1/usage's answer, as JSON.
	Usage map[string]any
	// Notices are the person's notice settings (JB-31).
	Notices map[string]any
	// Shared are the shared connectors the person may use (404, as from
	// a service before them, when nil); SharedTables each one's tables;
	// SharedResults the tables statements answer (any other fails as the
	// database would); SharedAsked each query asked, "<name>: <SQL>". One
	// not in Shared is refused, as the policy refuses it.
	Shared        []map[string]any
	SharedTables  map[string][]map[string]any
	SharedResults map[string]map[string]any
	SharedAsked   []string
	// SharedMCP serves each shared MCP connector's requests, by name,
	// for a signed-in person (EN-75).
	SharedMCP map[string]http.Handler
	// SharedAPIs serve each API connector's calls, by name, each request
	// with its path the one under the connector (EN-91); Receipts are the
	// receipts the person's git hooks' workflows sent (EN-92).
	SharedAPIs map[string]http.Handler
	Receipts   []map[string]any
	// Personal are the person's own assets the service keeps, by
	// "kind/name" (404, as from a service before them, when nil);
	// PersonalAllowed the kinds it keeps (EN-93). Reported are the runs
	// Blitz reported (EN-94); Submissions what the person submitted to share,
	// the newest first, and ShareRefusal the code a submission is refused
	// with ("": taken, judging) (EN-95).
	Personal        map[string]*PersonalAsset
	PersonalAllowed map[string]bool
	Reported        []map[string]any
	Submissions     []map[string]any
	ShareRefusal    string
	// Registry are the published assets its registry serves, by
	// "kind/name", each one version (EN-96, PK-16); RegistryToken a
	// registry token it takes besides a person's sign-in; Published what
	// was published to it.
	Registry      map[string]RegistryAsset
	RegistryToken string
	Published     []map[string]any
	// ConsentURL is where the person consents to connectors querying as
	// them (404, as from a service that can't, when empty); Consented
	// whether they have (EN-76). DELETE clears it.
	ConsentURL string
	Consented  bool
}

// RegistryAsset is a published asset the fake's registry serves.
type RegistryAsset struct {
	Version     string
	Description string
	Files       map[string]string
	Tags        []string
	Lifecycle   string
}

// PersonalAsset is one of the person's own assets as the fake keeps it.
type PersonalAsset struct {
	Revision int
	Files    map[string]string
}

// GoingRun is a run going now, with its job and workspace.
type GoingRun struct {
	ServiceRun
	Job       string `json:"job"`
	JobName   string `json:"job_name"`
	Workspace string `json:"workspace"`
}

// RunChange is one run's change on the runs' stream.
type RunChange struct {
	Run       string `json:"run"`
	Job       string `json:"job"`
	Workspace string `json:"workspace"`
	Status    string `json:"status"`
}

// ServiceJob is a job the service runs, as GET /api/v1/jobs answers it.
type ServiceJob struct {
	// Organization: one of the organization's own jobs (EN-45).
	Organization bool   `json:"organization,omitempty"`
	Description  string `json:"description,omitempty"`
	ID           string `json:"id"`
	URN          string `json:"urn"`
	Workspace    string `json:"workspace"`
	Name         string `json:"name"`
	Schedule     string `json:"schedule"`
	Enabled      bool   `json:"enabled"`
	// NextRun is when it runs next (nil: not scheduled).
	NextRun *time.Time `json:"next_run,omitempty"`
}

// ServiceRun is one of its runs.
type ServiceRun struct {
	Pending   map[string]string `json:"pending,omitempty"`
	ID        string            `json:"id"`
	URN       string            `json:"urn"`
	Trigger   string            `json:"trigger"`
	Status    string            `json:"status"`
	Note      string            `json:"note,omitempty"`
	Output    string            `json:"output,omitempty"`
	CostUSD   float64           `json:"cost_usd"`
	Created   time.Time         `json:"created"`
	Branch    string            `json:"branch,omitempty"`
	Artifacts string            `json:"artifacts,omitempty"`
	Merged    bool              `json:"merged,omitempty"`
	MergeNote string            `json:"merge_note,omitempty"`
}

// File is a file under a resource name.
type File struct {
	URN       string `json:"urn"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	MediaType string `json:"media_type"`
	Size      int64  `json:"size"`
}

// Artifact is one file a run kept.
type Artifact struct {
	MediaType, Body string
}

// CatalogFile is a file of the fake service's catalog.
type CatalogFile struct {
	Kind, Name, Lock, Data string
	// Groups are who it's for (everyone when none).
	Groups []string
	// Corrupt serves contents that don't match the file's hash; Missing
	// doesn't serve them at all.
	Corrupt, Missing bool
}

// Workspace is one of the fake service's workspaces.
type Workspace struct {
	Name, Role string
	Sync       bool
}

// NewService is a service whose identity provider is issuer, taking the
// ID tokens NewProvider gives; it names itself Acme Assist, offers the
// gateway and jobs, and signs Ana (ana@acme.com) in.
func NewService(t testing.TB, issuer string) *Service {
	_, key, _ := ed25519.GenerateKey(nil)
	s := &Service{
		Key:           key,
		KeyID:         "catalog-test",
		accepts:       map[string]bool{},
		Announce:      make(chan int, 4),
		quit:          make(chan struct{}),
		Workspaces:    map[string]Workspace{},
		Runs:          map[string]string{},
		repos:         t.TempDir(),
		Pushes:        make(chan string, 4),
		RunChanges:    make(chan RunChange, 4),
		EndRunStreams: make(chan struct{}, 4),
		issuer:        issuer,
		sessions:      map[string]string{},
		Ended:         map[string]bool{},
		Access:        map[string]string{},
		ExpiresIn:     600,
	}
	mux := http.NewServeMux()
	s.registerAuthRoutes(mux)
	s.registerCatalogRoutes(mux)
	s.registerWorkspaceRoutes(mux)
	s.registerRunRoutes(mux)
	s.registerJobRoutes(mux)
	s.registerResourceRoutes(mux)
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// Close ends the watch streams, then the server.
func (s *Service) Close() {
	s.quitOnce.Do(func() { close(s.quit) })
	s.Server.Close()
}

func refuse(w http.ResponseWriter, status int, code, msg string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": msg})
}

func (s *Service) issueSession(w http.ResponseWriter, session string) {
	s.n++
	refresh, access := fmt.Sprintf("rt-%d", s.n), fmt.Sprintf("at-%d", s.n)
	s.sessions[refresh], s.Access[access] = session, session
	out := map[string]any{
		"access_token":  access,
		"refresh_token": refresh,
		"expires_in":    s.ExpiresIn,
		"person":        map[string]any{"id": "p1", "email": "ana@acme.com", "name": "Ana", "roles": []string{"member"}},
	}
	if s.Terms != "" {
		out["terms"] = map[string]string{"version": s.Terms}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Service) signedIn(w http.ResponseWriter, r *http.Request) bool {
	s.Mu.Lock()
	_, ok := s.Access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	s.Mu.Unlock()
	if !ok {
		refuse(w, http.StatusUnauthorized, "unauthenticated", "Sign in first.")
	}
	return ok
}

func (s *Service) signingKey() ed25519.PrivateKey {
	if s.Forged {
		_, key, _ := ed25519.GenerateKey(nil)
		return key
	}
	return s.Key
}

// seal signs v as the service does: its JSON in base64url, signed with
// Ed25519 over "blitz-enterprise/v1", NUL, the key's ID, NUL and the
// payload.
func seal(kid string, key ed25519.PrivateKey, v any) []byte {
	payload, _ := json.Marshal(v)
	signed := append([]byte("blitz-enterprise/v1\x00"+kid+"\x00"), payload...)
	env, _ := json.Marshal(map[string]string{
		"kid":       kid,
		"payload":   base64.RawURLEncoding.EncodeToString(payload),
		"signature": base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, signed)),
	})
	return env
}
