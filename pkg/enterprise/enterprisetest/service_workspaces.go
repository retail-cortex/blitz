// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprisetest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func (s *Service) registerWorkspaceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/workspaces", s.handleListWorkspaces)
	mux.HandleFunc("POST /api/v1/workspaces", s.handleCreateWorkspace)
	mux.HandleFunc("GET /api/v1/workspaces/{handle}/watch", s.handleWatchWorkspace)
	s.registerGitRoute(mux)
}

func (s *Service) workspaceView(handle string, ws Workspace) map[string]any {
	return map[string]any{
		"workspace": map[string]any{
			"id": WorkspaceID(handle), "handle": handle, "name": ws.Name, "role": ws.Role, "sync": ws.Sync,
		},
		"clone_url": s.URL + "/git/" + handle + ".git",
	}
}

func (s *Service) handleListWorkspaces(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if s.ListDown {
		refuse(w, http.StatusServiceUnavailable, "unavailable", "")
		return
	}
	handles := make([]string, 0, len(s.Workspaces))
	for h := range s.Workspaces {
		handles = append(handles, h)
	}
	sort.Strings(handles)
	out := []map[string]any{}
	for _, h := range handles {
		out = append(out, s.workspaceView(h, s.Workspaces[h]))
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"workspaces": out})
}

func (s *Service) handleCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	if !s.signedIn(w, r) {
		return
	}
	var in struct {
		Name, Handle string
		Personal     bool
	}
	_ = json.NewDecoder(r.Body).Decode(&struct {
		Name     *string `json:"name"`
		Handle   *string `json:"handle"`
		Personal *bool   `json:"personal"`
	}{&in.Name, &in.Handle, &in.Personal})
	if in.Handle == "" {
		in.Handle = strings.ToLower(strings.ReplaceAll(in.Name, " ", "-"))
	}
	if in.Personal {
		in.Handle = "~ana/" + in.Handle
	}
	s.Mu.Lock()
	_, taken := s.Workspaces[in.Handle]
	s.Mu.Unlock()
	if taken {
		refuse(w, http.StatusConflict, "taken", "a workspace has that handle already")
		return
	}
	ws := Workspace{Name: in.Name, Role: "owner", Sync: true}
	// Empty, as the service makes a new workspace's.
	if err := s.makeRepo(in.Handle, false); err != nil {
		refuse(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.Mu.Lock()
	s.Workspaces[in.Handle] = ws
	s.Mu.Unlock()
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(s.workspaceView(in.Handle, ws))
}

func (s *Service) handleWatchWorkspace(w http.ResponseWriter, r *http.Request) {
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
		case h := <-s.Pushes:
			if h == r.PathValue("handle") {
				fmt.Fprintf(w, "event: push\ndata: {\"ref\":\"refs/heads/main\",\"commit\":\"c\",\"by\":\"bo@acme.com\"}\n\n")
				w.(http.Flusher).Flush()
			}
		}
	}
}

func (s *Service) registerGitRoute(mux *http.ServeMux) {
	git, err := exec.LookPath("git")
	if err != nil {
		return
	}
	backend := &cgi.Handler{
		Path: git,
		Args: []string{"http-backend"},
		Root: "/git",
		Env:  []string{"GIT_PROJECT_ROOT=" + s.repos, "GIT_HTTP_EXPORT_ALL=1"},
	}
	mux.HandleFunc("/git/", func(w http.ResponseWriter, r *http.Request) {
		_, pass, _ := r.BasicAuth()
		s.Mu.Lock()
		_, ok := s.Access[pass]
		s.Mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="Blitz"`)
			http.Error(w, "sign in", http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	})
}

// AddWorkspace makes a workspace with a first commit (README.md), with
// the person in role.
func (s *Service) AddWorkspace(t testing.TB, handle, name, role string) {
	t.Helper()
	if err := s.addRepo(handle); err != nil {
		t.Fatal(err)
	}
	s.Mu.Lock()
	s.Workspaces[handle] = Workspace{Name: name, Role: role, Sync: true}
	s.Mu.Unlock()
}

// WorkspaceID is the fake service's ID for the workspace handle.
func WorkspaceID(handle string) string {
	return "ws-" + strings.NewReplacer("~", "", "/", "-").Replace(handle)
}

// addRepo makes handle's bare repository, with a first commit.
func (s *Service) addRepo(handle string) error { return s.makeRepo(handle, true) }

// makeRepo makes handle's bare repository, with a first commit when first
// (an empty one, as the service makes for a new workspace, when not).
func (s *Service) makeRepo(handle string, first bool) error {
	bare := filepath.Join(s.repos, filepath.FromSlash(handle)+".git")
	work, err := os.MkdirTemp("", "ws")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	// Each step: the folder it runs in, then git's arguments.
	steps := [][]string{{s.repos, "init", "--bare", bare}}
	if first {
		if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("# "+handle+"\n"), 0o600); err != nil {
			return err
		}
		steps = append(steps, []string{work, "init"}, []string{work, "add", "-A"}, []string{work, "commit", "-m", "First"}, []string{work, "push", bare, "HEAD:main"})
	}
	steps = append(steps, []string{bare, "config", "http.receivepack", "true"}, []string{bare, "symbolic-ref", "HEAD", "refs/heads/main"})
	for _, st := range steps {
		cmd := exec.Command("git", append([]string{"-c", "user.name=Ana", "-c", "user.email=ana@acme.com", "-c", "init.defaultBranch=main"}, st[1:]...)...)
		cmd.Dir = st[0]
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %v: %s", st[1:], err, out)
		}
	}
	return nil
}

// mainJobs are the WORKER.md files on main in the bare repository, by
// their jobs' names.
func mainJobs(bare string) (map[string][]byte, error) {
	out := map[string][]byte{}
	list, err := exec.Command("git", "--git-dir", bare, "ls-tree", "-r", "--name-only", "main", "--", ".agents/workers").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-tree: %w", err)
	}
	for _, p := range strings.Fields(string(list)) {
		rest, ok := strings.CutPrefix(p, ".agents/workers/")
		name, file, _ := strings.Cut(rest, "/")
		if !ok || file != "WORKER.md" {
			continue
		}
		data, err := exec.Command("git", "--git-dir", bare, "show", "main:"+p).Output()
		if err != nil {
			return nil, fmt.Errorf("git show: %w", err)
		}
		out[name] = data
	}
	return out, nil
}

// Repo is the bare repository of a workspace, for a test to look in.
func (s *Service) Repo(handle string) string {
	return filepath.Join(s.repos, filepath.FromSlash(handle)+".git")
}
