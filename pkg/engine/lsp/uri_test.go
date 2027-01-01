// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testWSLDriveRoot = `C:\Users\ryan\repo`
	testWSLDriveMain = `C:\Users\ryan\repo\main.go`
	testWSLRepoUNC   = `\\wsl.localhost\Ubuntu-24.04\home\u\repo`
	testWSLMainUNC   = `\\wsl.localhost\Ubuntu-24.04\home\u\repo\main.go`
	testWSLSpaceURI  = "file:///mnt/d/My%20Projects/blitz/main.go"
	testWSLDriveURI  = "file:///mnt/c/Users/ryan/repo/main.go"
	testWSLRootURI   = "file:///mnt/c/Users/ryan/repo"
	testWSLDefURI    = "file:///mnt/c/Users/ryan/repo/def.go"
	testWSLLinuxMain = "file:///home/u/repo/main.go"
)

// TestNewURIMapper verifies WSL mode activation and distro selection from
// Server.WSL settings and UNC workspace roots (Implements: ENV-02, ENV-04).
func TestNewURIMapper(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		serverWSL string
		root      string
		want      uriMapper
	}{
		{"host native windows drive", "", testWSLDriveRoot, uriMapper{}},
		{"host native posix path", "", `/home/ryan/repo`, uriMapper{}},
		{"explicit true enables wsl with empty distro", "true", testWSLDriveRoot, uriMapper{wsl: true}},
		{"explicit default enables wsl case-insensitively", "DEFAULT", testWSLDriveRoot, uriMapper{wsl: true}},
		{"explicit distro name", "Ubuntu-24.04", testWSLDriveRoot, uriMapper{wsl: true, distro: "Ubuntu-24.04"}},
		{"unc wsl.localhost auto-enables wsl", "", testWSLRepoUNC, uriMapper{wsl: true, distro: "Ubuntu-24.04"}},
		{"unc wsl$ auto-enables wsl", "", `\\wsl$\Debian\srv\app`, uriMapper{wsl: true, distro: "Debian"}},
		{"true preserves unc distro", "true", testWSLRepoUNC, uriMapper{wsl: true, distro: "Ubuntu-24.04"}},
		{"explicit distro overrides unc distro", "Debian", testWSLRepoUNC, uriMapper{wsl: true, distro: "Debian"}},
		{"malformed distro rejected on non-unc root", "Ubuntu --user root", testWSLDriveRoot, uriMapper{}},
		{"malformed distro falls back to unc distro", "Ubuntu --user root", testWSLRepoUNC, uriMapper{wsl: true, distro: "Ubuntu-24.04"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, newURIMapper(tc.serverWSL, tc.root))
		})
	}
}

// TestURIMapperToURI verifies host-path to LSP URI conversion for host-native,
// WSL /mnt/<drive>, and \\wsl.localhost UNC paths (Implements: ENV-02, ENV-04).
func TestURIMapperToURI(t *testing.T) {
	t.Parallel()

	nativeFile := filepath.Join(t.TempDir(), "a.go")
	cases := []struct {
		name     string
		mapper   uriMapper
		hostPath string
		want     string
	}{
		{"wsl drive path", uriMapper{wsl: true}, testWSLDriveMain, testWSLDriveURI},
		{"wsl drive path with spaces", uriMapper{wsl: true}, `D:\My Projects\blitz\main.go`, testWSLSpaceURI},
		{"wsl unc wsl.localhost path", uriMapper{wsl: true, distro: "Ubuntu-24.04"}, testWSLMainUNC, testWSLLinuxMain},
		{"wsl unc wsl$ path", uriMapper{wsl: true, distro: "Ubuntu-24.04"}, `\\wsl$\Ubuntu-24.04\home\u\repo`, "file:///home/u/repo"},
		{"host native delegates to fileURI", uriMapper{}, nativeFile, fileURI(nativeFile)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.mapper.ToURI(tc.hostPath))
		})
	}
}

// TestURIMapperFromURI verifies incoming LSP URI conversion back to host paths
// for host-native, WSL /mnt/<drive>, and \\wsl.localhost UNC URIs
// (Implements: ENV-02, ENV-04).
func TestURIMapperFromURI(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		mapper uriMapper
		uri    string
		want   string
	}{
		{"host native windows file URI", uriMapper{}, "file:///C:/Users/ryan/repo/main.go", filepath.FromSlash("C:/Users/ryan/repo/main.go")},
		{"host native posix file URI", uriMapper{}, testWSLLinuxMain, filepath.FromSlash("/home/u/repo/main.go")},
		{"wsl mnt drive URI", uriMapper{wsl: true}, testWSLDriveURI, testWSLDriveMain},
		{"wsl mnt drive URI with encoded space", uriMapper{wsl: true}, testWSLSpaceURI, `D:\My Projects\blitz\main.go`},
		{"wsl native linux URI with distro maps to UNC", uriMapper{wsl: true, distro: "Ubuntu-24.04"}, testWSLLinuxMain, testWSLMainUNC},
		{"wsl native linux URI without distro stays posix", uriMapper{wsl: true}, "file:///usr/local/go/src/fmt/print.go", "/usr/local/go/src/fmt/print.go"},
		{"non-file scheme unchanged", uriMapper{wsl: true, distro: "Ubuntu-24.04"}, "untitled:Untitled-1", "untitled:Untitled-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.mapper.FromURI(tc.uri))
		})
	}
}

// TestURIMapperNormalURI verifies URI canonicalization in host and WSL modes
// (Implements: ENV-02, ENV-04).
func TestURIMapperNormalURI(t *testing.T) {
	t.Parallel()

	nativeURI := fileURI(filepath.Join(t.TempDir(), "a.go"))
	cases := []struct {
		name   string
		mapper uriMapper
		uri    string
		want   string
	}{
		{"wsl cleans dot segments in mnt path", uriMapper{wsl: true}, "file:///mnt/c/Users/ryan/repo/../repo/main.go", testWSLDriveURI},
		{"wsl cleans dot segments in unc distro path", uriMapper{wsl: true, distro: "Ubuntu-24.04"}, "file:///home/u/repo/../repo/main.go", testWSLLinuxMain},
		{"wsl cleans native linux path when distro empty", uriMapper{wsl: true}, "file:///home/u/a/../b/main.go", "file:///home/u/b/main.go"},
		{"wsl passes through non-file URI", uriMapper{wsl: true}, "https://example.com/a", "https://example.com/a"},
		{"host native delegates to normalURI", uriMapper{}, nativeURI, normalURI(nativeURI)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.mapper.NormalURI(tc.uri))
		})
	}
}

// TestTSServerLibForWSLSkipsHostLookup verifies that WSL-mode TypeScript
// servers do not receive a Windows-host tsserver.path (Implements: ENV-02, ENV-04).
func TestTSServerLibForWSLSkipsHostLookup(t *testing.T) {
	t.Parallel()

	ws := t.TempDir()
	tsLib := filepath.Join(ws, "node_modules", "typescript", "lib")
	require.NoError(t, os.MkdirAll(tsLib, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(tsLib, "tsserver.js"), []byte("// ts"), 0o644))

	m := NewManager(ws, nil, nil)
	t.Cleanup(m.Close)

	assert.Equal(t, tsLib, m.tsserverLibFor(ws, "typescript-language-server", false))
	assert.Empty(t, m.tsserverLibFor(ws, "typescript-language-server", true))
}

// TestSetServersDetectsWSLChange verifies toggling Server.WSL restarts the
// language server so it re-initializes with the updated URI mapper
// (Implements: ENV-02, ENV-04).
func TestSetServersDetectsWSLChange(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(src, []byte("package main\n"), 0o644))

	f := &fakeServer{answer: func(_ *fakeServer, method string, _ json.RawMessage) (any, string) {
		if method == "initialize" {
			return map[string]any{"capabilities": map[string]any{}}, ""
		}
		return nil, ""
	}}
	srv := Server{Language: "go", Command: []string{"gopls"}, Extensions: []string{".go"}}
	m := NewManager(dir, []Server{srv}, f.launcher())
	t.Cleanup(m.Close)

	_, err := m.For(context.Background(), src)
	require.NoError(t, err)
	assert.Equal(t, 1, f.launched())

	srv.WSL = "Ubuntu-24.04"
	m.SetServers([]Server{srv})

	_, err = m.For(context.Background(), src)
	require.NoError(t, err)
	assert.Equal(t, 2, f.launched())
}

type wslFakeRecorder struct {
	mu          sync.Mutex
	initRootURI string
	initFolders []any
	openedURIs  []string
	closedURIs  []string
	defReqURI   string
	hoverReqURI string
	outlineURI  string
	defReplyURI string
	diagMsg     string
}

func newWSLFakeServer(rec *wslFakeRecorder) *fakeServer {
	return &fakeServer{answer: func(fs *fakeServer, method string, params json.RawMessage) (any, string) {
		switch method {
		case "initialize":
			var p map[string]any
			_ = json.Unmarshal(params, &p)
			rec.mu.Lock()
			rec.initRootURI, _ = p["rootUri"].(string)
			rec.initFolders, _ = p["workspaceFolders"].([]any)
			rec.mu.Unlock()
			return map[string]any{"capabilities": map[string]any{}}, ""
		case "textDocument/didOpen":
			var p struct {
				TextDocument struct {
					URI     string `json:"uri"`
					Version int    `json:"version"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(params, &p)
			rec.mu.Lock()
			rec.openedURIs = append(rec.openedURIs, p.TextDocument.URI)
			rec.mu.Unlock()
			fs.notify("textDocument/publishDiagnostics", map[string]any{
				"uri": p.TextDocument.URI, "version": p.TextDocument.Version,
				"diagnostics": []any{map[string]any{
					"range":    map[string]any{"start": map[string]any{"line": 1, "character": 5}, "end": map[string]any{"line": 1, "character": 8}},
					"severity": 2,
					"message":  rec.diagMsg,
				}},
			})
		case "textDocument/didClose":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(params, &p)
			rec.mu.Lock()
			rec.closedURIs = append(rec.closedURIs, p.TextDocument.URI)
			rec.mu.Unlock()
		case "textDocument/definition":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(params, &p)
			rec.mu.Lock()
			rec.defReqURI = p.TextDocument.URI
			rec.mu.Unlock()
			return []any{map[string]any{
				"uri":   rec.defReplyURI,
				"range": map[string]any{"start": map[string]any{"line": 3, "character": 4}, "end": map[string]any{"line": 3, "character": 7}},
			}}, ""
		case "textDocument/hover":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(params, &p)
			rec.mu.Lock()
			rec.hoverReqURI = p.TextDocument.URI
			rec.mu.Unlock()
			return map[string]any{"contents": map[string]any{"kind": "plaintext", "value": "func Foo()"}}, ""
		case "textDocument/documentSymbol":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(params, &p)
			rec.mu.Lock()
			rec.outlineURI = p.TextDocument.URI
			rec.mu.Unlock()
			return []any{map[string]any{
				"name": "Bar", "kind": 12,
				"range":          map[string]any{"start": map[string]any{"line": 1, "character": 0}, "end": map[string]any{"line": 1, "character": 13}},
				"selectionRange": map[string]any{"start": map[string]any{"line": 1, "character": 5}, "end": map[string]any{"line": 1, "character": 8}},
			}}, ""
		case "workspace/symbol":
			return []any{map[string]any{
				"name": "Bar", "kind": 12,
				"location": map[string]any{
					"uri":   rec.defReplyURI,
					"range": map[string]any{"start": map[string]any{"line": 1, "character": 5}, "end": map[string]any{"line": 1, "character": 8}},
				},
			}}, ""
		}
		return nil, ""
	}}
}

// TestManagerWSLRoundTrip exercises a full Manager round-trip against a fake
// LSP server speaking /mnt/c/... URIs, verifying outbound rootUri,
// workspaceFolders, didOpen, definition, hover, didClose, and inbound
// publishDiagnostics + Location translation (Implements: ENV-02, ENV-04).
func TestManagerWSLRoundTrip(t *testing.T) {
	t.Parallel()

	rec := &wslFakeRecorder{defReplyURI: testWSLDefURI, diagMsg: "wsl diagnostic"}
	f := newWSLFakeServer(rec)
	m := NewManager(testWSLDriveRoot, []Server{{
		Language: "go", Command: []string{"gopls"}, Extensions: []string{".go"}, WSL: "Ubuntu-24.04",
	}}, f.launcher())
	t.Cleanup(m.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := m.For(ctx, testWSLDriveMain)
	require.NoError(t, err)
	info := m.OpenDocument(ctx, "editor-1", testWSLDriveMain, "package main\nfunc Foo() {}\n", 1)
	require.Equal(t, StateReady, info.State)

	diagCh := make(chan DocumentDiagnostics, 4)
	wctx, wcancel := context.WithCancel(ctx)
	go func() {
		_ = m.WatchDiagnostics(wctx, "editor-1", func(dd DocumentDiagnostics) error { diagCh <- dd; return nil })
	}()
	select {
	case gotDD := <-diagCh:
		require.Len(t, gotDD.Diagnostics, 1)
		assert.Equal(t, "wsl diagnostic", gotDD.Diagnostics[0].Message)
	case <-ctx.Done():
		t.Fatal("timed out waiting for WSL diagnostics")
	}
	wcancel()

	locs, err := m.DocumentDefinition(ctx, info.ID, 1, 2, 6)
	require.NoError(t, err)
	require.Len(t, locs, 1)
	assert.True(t, locs[0].Path == "def.go" || locs[0].Path == `C:\Users\ryan\repo\def.go`, "got %q", locs[0].Path)

	hover, err := m.DocumentHover(ctx, info.ID, 1, 2, 6)
	require.NoError(t, err)
	assert.Equal(t, "func Foo()", hover)

	require.NoError(t, m.CloseDocument(info.ID))
	require.Eventually(t, func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return len(rec.closedURIs) == 1
	}, 2*time.Second, 5*time.Millisecond)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Equal(t, testWSLRootURI, rec.initRootURI)
	require.Len(t, rec.initFolders, 1)
	folderMap, ok := rec.initFolders[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, testWSLRootURI, folderMap["uri"])
	assert.Equal(t, []string{testWSLDriveURI}, rec.openedURIs)
	assert.Equal(t, testWSLDriveURI, rec.defReqURI)
	assert.Equal(t, testWSLDriveURI, rec.hoverReqURI)
	assert.Equal(t, []string{testWSLDriveURI}, rec.closedURIs)
	assert.True(t, strings.HasPrefix(rec.initRootURI, "file:///mnt/c/"))
}

// TestManagerWSLDiskToolsRoundTrip exercises disk-backed agent LSP operations
// (Diagnostics, DocumentSymbols, Symbols) with a WSL-enabled server
// (Implements: ENV-02, ENV-04).
func TestManagerWSLDiskToolsRoundTrip(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(src, []byte("package main\nfunc Bar() {}\n"), 0o644))

	wantSrcURI := newURIMapper("true", dir).ToURI(src)
	rec := &wslFakeRecorder{defReplyURI: wantSrcURI, diagMsg: "disk wsl warning"}
	m := NewManager(dir, []Server{{
		Language: "go", Command: []string{"gopls"}, Extensions: []string{".go"}, WSL: "true",
	}}, newWSLFakeServer(rec).launcher())
	t.Cleanup(m.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	diags, err := m.Diagnostics(ctx, src, 2*time.Second)
	require.NoError(t, err)
	require.Len(t, diags, 1)
	assert.Equal(t, "disk wsl warning", diags[0].Message)
	assert.Equal(t, "warning", diags[0].Severity)
	assert.Equal(t, 2, diags[0].Line)

	outline, err := m.DocumentSymbols(ctx, src)
	require.NoError(t, err)
	require.Len(t, outline, 1)
	assert.Equal(t, "Bar", outline[0].Name)

	syms, err := m.Symbols(ctx, src, "Bar")
	require.NoError(t, err)
	require.Len(t, syms, 1)
	assert.Equal(t, "main.go", syms[0].Location.Path)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Equal(t, wantSrcURI, rec.outlineURI)
}

// TestPythonWSLSkipsHostPaths verifies WSL-mode Python servers do not receive
// host Windows pythonPath or sitePackages settings (Implements: ENV-02).
func TestPythonWSLSkipsHostPaths(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.py"), []byte("x = 1\n"), 0o644))
	for _, rel := range []string{".venv/bin/python", ".venv/Scripts/python.exe"} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(""), 0o755))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// WSL-hosted pyright: must NOT receive host pythonPath / sitePackages.
	recWSL := &wslFakeRecorder{}
	mWSL := NewManager(dir, []Server{{
		Language: "python", Command: []string{"pyright-langserver", "--stdio"}, Extensions: []string{".py"}, WSL: "Ubuntu-24.04",
	}}, newWSLFakeServer(recWSL).launcher())
	mWSL.TrustRepoCode(func() bool { return true })
	t.Cleanup(mWSL.Close)

	sWSL, err := mWSL.For(ctx, filepath.Join(dir, "app.py"))
	require.NoError(t, err)
	assert.Nil(t, sWSL.c.settings, "WSL python server must not receive host pythonPath or sitePackages")

	// Host-native pyright in the same trusted workspace DOES receive pythonPath.
	recHost := &wslFakeRecorder{}
	mHost := NewManager(dir, []Server{{
		Language: "python", Command: []string{"pyright-langserver", "--stdio"}, Extensions: []string{".py"},
	}}, newWSLFakeServer(recHost).launcher())
	mHost.TrustRepoCode(func() bool { return true })
	t.Cleanup(mHost.Close)

	sHost, err := mHost.For(ctx, filepath.Join(dir, "app.py"))
	require.NoError(t, err)
	require.NotNil(t, sHost.c.settings)
	pySettings, ok := sHost.c.settings["python"].(map[string]any)
	require.True(t, ok)
	assert.NotEmpty(t, pySettings["pythonPath"])
}
