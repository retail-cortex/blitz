// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprisetest

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func authedService(t *testing.T) *Service {
	t.Helper()
	p := NewProvider(t)
	s := NewService(t, p.URL)
	s.Mu.Lock()
	s.Access["tok"] = "s1"
	s.Mu.Unlock()
	return s
}

func doReq(t *testing.T, method, rawURL, token, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, rawURL, strings.NewReader(body))
	require.NoError(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return res.StatusCode, data
}

func commitWorkerFiles(t *testing.T, bare string, files map[string]string) {
	t.Helper()
	work := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=Ana", "-c", "user.email=ana@acme.com"}, args...)...)
		cmd.Dir = work
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	runGit("clone", bare, ".")
	for rel, content := range files {
		full := filepath.Join(work, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	runGit("add", "-A")
	runGit("commit", "-m", "Add workers")
	runGit("push", "origin", "HEAD:main")
}

func TestNoticesRoutes(t *testing.T) {
	s := authedService(t)
	cases := []struct {
		name   string
		method string
		token  string
		body   string
		want   int
		check  func(t *testing.T, data []byte)
	}{
		{name: "get unauthorized", method: http.MethodGet, want: http.StatusUnauthorized},
		{name: "put unauthorized", method: http.MethodPut, body: `{}`, want: http.StatusUnauthorized},
		{
			name: "get default notices", method: http.MethodGet, token: "tok", want: http.StatusOK,
			check: func(t *testing.T, data []byte) {
				var out map[string]any
				require.NoError(t, json.Unmarshal(data, &out))
				assert.Equal(t, true, out["email"])
				assert.Equal(t, true, out["email_available"])
			},
		},
		{
			name: "put rejects non-https webhook", method: http.MethodPut, token: "tok",
			body: `{"email":false,"webhook":"http://insecure.example/hook"}`, want: http.StatusBadRequest,
		},
		{
			name: "put stores valid webhook", method: http.MethodPut, token: "tok",
			body: `{"email":false,"webhook":"https://hooks.example/blitz","every_run":true}`, want: http.StatusOK,
			check: func(t *testing.T, data []byte) {
				var out map[string]any
				require.NoError(t, json.Unmarshal(data, &out))
				assert.Equal(t, "https://hooks.example/blitz", out["webhook"])
				assert.Equal(t, true, out["email_available"])
			},
		},
		{
			name: "get returns stored notices", method: http.MethodGet, token: "tok", want: http.StatusOK,
			check: func(t *testing.T, data []byte) {
				var out map[string]any
				require.NoError(t, json.Unmarshal(data, &out))
				assert.Equal(t, true, out["every_run"])
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, data := doReq(t, tc.method, s.URL+"/api/v1/notices", tc.token, tc.body)
			assert.Equal(t, tc.want, code)
			if tc.check != nil {
				tc.check(t, data)
			}
		})
	}
}

func TestReadWorkspaceJobs(t *testing.T) {
	s := authedService(t)
	s.AddWorkspace(t, "acme", "Acme", "owner")
	commitWorkerFiles(t, s.Repo("acme"), map[string]string{
		".agents/workers/daily/WORKER.md": "---\nname: daily\nruns_on: service\nschedule: 0 9 * * *\n---\nRun daily.\n",
		".agents/workers/local/WORKER.md": "---\nname: local\n---\nRun locally.\n",
		".agents/workers/bad/WORKER.md":   "---\nname: [broken\n---\nBad YAML.\n",
		".agents/workers/daily/notes.txt": "ignored",
	})

	// Empty repo created via API has no main branch yet, triggering unreadable (502).
	code, _ := doReq(t, http.MethodPost, s.URL+"/api/v1/workspaces", "tok", `{"name":"Empty Space"}`)
	require.Equal(t, http.StatusCreated, code)

	cases := []struct {
		name   string
		handle string
		token  string
		want   int
		check  func(t *testing.T, data []byte)
	}{
		{name: "unauthorized", handle: "acme", want: http.StatusUnauthorized},
		{name: "unknown workspace", handle: "missing", token: "tok", want: http.StatusNotFound},
		{name: "unreadable empty repo", handle: "empty-space", token: "tok", want: http.StatusBadGateway},
		{
			name: "reads service jobs and skips others", handle: "acme", token: "tok", want: http.StatusOK,
			check: func(t *testing.T, data []byte) {
				var out struct {
					Jobs    []ServiceJob      `json:"jobs"`
					Skipped map[string]string `json:"skipped"`
				}
				require.NoError(t, json.Unmarshal(data, &out))
				require.Len(t, out.Jobs, 1)
				assert.Equal(t, "daily", out.Jobs[0].Name)
				assert.Contains(t, out.Skipped["local"], "runs_on: service")
				assert.Contains(t, out.Skipped["bad"], "doesn't read")
			},
		},
		{
			name: "second read is idempotent", handle: "acme", token: "tok", want: http.StatusOK,
			check: func(t *testing.T, data []byte) {
				var out struct {
					Jobs []ServiceJob `json:"jobs"`
				}
				require.NoError(t, json.Unmarshal(data, &out))
				assert.Len(t, out.Jobs, 1)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, data := doReq(t, http.MethodPost, s.URL+"/api/v1/workspaces/"+tc.handle+"/jobs/read", tc.token, "")
			assert.Equal(t, tc.want, code)
			if tc.check != nil {
				tc.check(t, data)
			}
		})
	}
}

func TestJobsRunsAnswerAndMerged(t *testing.T) {
	s := authedService(t)
	s.ServiceJobs = []ServiceJob{{ID: "j1", Name: "digest"}}
	s.Going = []GoingRun{{Job: "j1", JobName: "digest", ServiceRun: ServiceRun{ID: "r-go", Status: "running"}}}
	s.Waiting = []GoingRun{{Job: "j1", JobName: "digest", ServiceRun: ServiceRun{ID: "r-wait", Status: "paused", Pending: map[string]string{"tool": "shell"}}}}
	s.ServiceRuns = map[string][]ServiceRun{
		"j1": {
			{ID: "r-branch", Status: "succeeded", Branch: "job/j1/r-branch", MergeNote: "conflict"},
			{ID: "r-nobranch", Status: "succeeded"},
		},
	}

	cases := []struct {
		name   string
		method string
		path   string
		token  string
		body   string
		want   int
		check  func(t *testing.T, data []byte)
	}{
		{name: "going runs unauthorized", method: http.MethodGet, path: "/api/v1/runs", want: http.StatusUnauthorized},
		{name: "going runs ok", method: http.MethodGet, path: "/api/v1/runs", token: "tok", want: http.StatusOK},
		{name: "pending runs ok", method: http.MethodGet, path: "/api/v1/runs/pending", token: "tok", want: http.StatusOK},
		{
			name: "answer waiting run", method: http.MethodPost, path: "/api/v1/runs/r-wait/answer",
			token: "tok", body: `{"approve":true,"note":"ok"}`, want: http.StatusOK,
			check: func(t *testing.T, data []byte) {
				var out ServiceRun
				require.NoError(t, json.Unmarshal(data, &out))
				assert.Equal(t, "running", out.Status)
				assert.Nil(t, out.Pending)
			},
		},
		{name: "merged unauthorized", method: http.MethodPost, path: "/api/v1/jobs/j1/runs/r-branch/merged", want: http.StatusUnauthorized},
		{name: "merged unknown job", method: http.MethodPost, path: "/api/v1/jobs/nope/runs/r-branch/merged", token: "tok", want: http.StatusNotFound},
		{name: "merged run without branch", method: http.MethodPost, path: "/api/v1/jobs/j1/runs/r-nobranch/merged", token: "tok", want: http.StatusNotFound},
		{
			name: "merged run with branch", method: http.MethodPost, path: "/api/v1/jobs/j1/runs/r-branch/merged",
			token: "tok", want: http.StatusOK,
			check: func(t *testing.T, data []byte) {
				var out ServiceRun
				require.NoError(t, json.Unmarshal(data, &out))
				assert.True(t, out.Merged)
				assert.Empty(t, out.MergeNote)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, data := doReq(t, tc.method, s.URL+tc.path, tc.token, tc.body)
			assert.Equal(t, tc.want, code)
			if tc.check != nil {
				tc.check(t, data)
			}
		})
	}
}

func TestWorkspacesAndGitBackend(t *testing.T) {
	s := authedService(t)
	s.ListDown = true
	code, _ := doReq(t, http.MethodGet, s.URL+"/api/v1/workspaces", "tok", "")
	assert.Equal(t, http.StatusServiceUnavailable, code)
	s.ListDown = false

	cases := []struct {
		name   string
		body   string
		want   int
		handle string
	}{
		{name: "derived handle", body: `{"name":"Team Alpha"}`, want: http.StatusCreated, handle: "team-alpha"},
		{name: "personal workspace", body: `{"name":"Notes","handle":"notes","personal":true}`, want: http.StatusCreated, handle: "~ana/notes"},
		{name: "duplicate handle conflict", body: `{"name":"Dup","handle":"team-alpha"}`, want: http.StatusConflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, data := doReq(t, http.MethodPost, s.URL+"/api/v1/workspaces", "tok", tc.body)
			assert.Equal(t, tc.want, code)
			if tc.handle != "" {
				assert.Contains(t, string(data), tc.handle)
			}
		})
	}

	s.AddWorkspace(t, "repo1", "Repo One", "owner")
	req, err := http.NewRequest(http.MethodGet, s.URL+"/git/repo1.git/info/refs?service=git-upload-pack", nil)
	require.NoError(t, err)
	req.SetBasicAuth("blitz", "tok")
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	res.Body.Close()
	assert.Equal(t, http.StatusOK, res.StatusCode)
}

func TestWatchStreamsShutdown(t *testing.T) {
	cases := []struct {
		name  string
		path  string
		close func(s *Service)
	}{
		{name: "runs watch closes on EndRunStreams", path: "/api/v1/runs/watch", close: func(s *Service) { close(s.EndRunStreams) }},
		{name: "runs watch closes on service Close", path: "/api/v1/runs/watch", close: func(s *Service) { s.Close() }},
		{name: "catalog watch closes on Announce close", path: "/api/v1/catalog/watch", close: func(s *Service) { close(s.Announce) }},
		{name: "catalog watch closes on service Close", path: "/api/v1/catalog/watch", close: func(s *Service) { s.Close() }},
		{name: "workspace watch closes on service Close", path: "/api/v1/workspaces/acme/watch", close: func(s *Service) { s.Close() }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := authedService(t)
			req, err := http.NewRequest(http.MethodGet, s.URL+tc.path, nil)
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer tok")
			res, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer res.Body.Close()
			assert.Equal(t, http.StatusOK, res.StatusCode)

			br := bufio.NewReader(res.Body)
			line, err := br.ReadString('\n')
			require.NoError(t, err)
			assert.Contains(t, line, ": watching")

			done := make(chan error, 1)
			go func() {
				_, readErr := io.ReadAll(br)
				done <- readErr
			}()
			tc.close(s)
			select {
			case err := <-done:
				assert.NoError(t, err)
			case <-time.After(3 * time.Second):
				t.Fatal("stream did not close")
			}
		})
	}
}

func TestArtifactsLimitAndKeptFiles(t *testing.T) {
	const (
		wsID  = "9b2f0c4e-1d2a-4b7e-9f00-1c2d3e4f5a6b"
		jobID = "51aa7e10-0b6c-4c2a-8d1e-2f3a4b5c6d7e"
		runID = "e8030f9a-7b1c-4d2e-a3f4-5b6c7d8e9f01"
	)
	s := authedService(t)
	s.Runs[runID] = "sec-1"
	s.MaxRunFiles = 1

	putArtifact := func(path, body string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPut, s.URL+"/api/v1/runs/"+runID+"/artifacts/"+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Blitz-Run-Secret", "sec-1")
		req.Header.Set("Content-Type", "text/plain")
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		res.Body.Close()
		return res.StatusCode
	}

	assert.Equal(t, http.StatusCreated, putArtifact("report.txt", "hello"))
	assert.Equal(t, http.StatusRequestEntityTooLarge, putArtifact("second.txt", "too many"))

	baseURN := "urn:blitz:artifacts:" + wsID + ":" + jobID + ":" + runID
	code, data := doReq(t, http.MethodGet, s.URL+"/api/v1/resources/"+baseURN+"?children", "tok", "")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, string(data), "report.txt")

	code, data = doReq(t, http.MethodGet, s.URL+"/api/v1/resources/"+baseURN+"/report.txt?content", "tok", "")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "hello", string(data))
}

func TestResourcesCatalogAndPolicyBranches(t *testing.T) {
	s := authedService(t)
	s.SharedMCP = map[string]http.Handler{
		"echo": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusAccepted)
		}),
	}
	s.Shared = []map[string]any{{"name": "sales"}}
	s.Policy = map[string]any{
		"items": []map[string]any{
			{"kind": "skill", "name": "opt", "state": "available", "on": false},
		},
	}

	cases := []struct {
		name   string
		method string
		path   string
		token  string
		body   string
		want   int
	}{
		{name: "connectors unauth", method: http.MethodGet, path: "/api/v1/connectors", want: http.StatusUnauthorized},
		{name: "consent get unauth", method: http.MethodGet, path: "/api/v1/connectors/consent", want: http.StatusUnauthorized},
		{name: "consent delete unauth", method: http.MethodDelete, path: "/api/v1/connectors/consent", want: http.StatusUnauthorized},
		{name: "mcp unauth", method: http.MethodGet, path: "/api/v1/mcp/echo", want: http.StatusUnauthorized},
		{name: "mcp missing", method: http.MethodGet, path: "/api/v1/mcp/nope", token: "tok", want: http.StatusNotFound},
		{name: "mcp proxy ok", method: http.MethodGet, path: "/api/v1/mcp/echo", token: "tok", want: http.StatusAccepted},
		{name: "db schema unauth", method: http.MethodGet, path: "/api/v1/databases/sales/schema", want: http.StatusUnauthorized},
		{name: "db schema forbidden", method: http.MethodGet, path: "/api/v1/databases/other/schema", token: "tok", want: http.StatusForbidden},
		{name: "db query unauth", method: http.MethodPost, path: "/api/v1/databases/sales/query", want: http.StatusUnauthorized},
		{name: "registry publish tested", method: http.MethodPost, path: "/api/v1/registry/skill/tested", token: "tok", body: `{}`, want: http.StatusAccepted},
		{name: "policy unauth", method: http.MethodGet, path: "/api/v1/policy", want: http.StatusUnauthorized},
		{name: "set item unauth", method: http.MethodPut, path: "/api/v1/me/items/skill/opt", body: `{"on":true}`, want: http.StatusUnauthorized},
		{name: "set item bad json", method: http.MethodPut, path: "/api/v1/me/items/skill/opt", token: "tok", body: `{}`, want: http.StatusBadRequest},
		{name: "set item missing", method: http.MethodPut, path: "/api/v1/me/items/skill/nope", token: "tok", body: `{"on":true}`, want: http.StatusNotFound},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _ := doReq(t, tc.method, s.URL+tc.path, tc.token, tc.body)
			assert.Equal(t, tc.want, code)
		})
	}
}
