// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package toolchain

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type archiveEntry struct {
	name     string
	body     string
	mode     int64
	isDir    bool
	linkname string
}

func buildTarGzBytes(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for _, e := range entries {
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		switch {
		case e.linkname != "":
			require.NoError(t, tw.WriteHeader(&tar.Header{
				Name:     e.name,
				Typeflag: tar.TypeSymlink,
				Linkname: e.linkname,
				Mode:     0o777,
			}))
		case e.isDir:
			require.NoError(t, tw.WriteHeader(&tar.Header{
				Name:     e.name,
				Typeflag: tar.TypeDir,
				Mode:     0o755,
			}))
		default:
			require.NoError(t, tw.WriteHeader(&tar.Header{
				Name:     e.name,
				Typeflag: tar.TypeReg,
				Size:     int64(len(e.body)),
				Mode:     mode,
			}))
			_, err := tw.Write([]byte(e.body))
			require.NoError(t, err)
		}
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gzw.Close())
	return buf.Bytes()
}

func buildZipBytes(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{
			Name:   e.name,
			Method: zip.Deflate,
		}
		if e.isDir {
			hdr.SetMode(os.ModeDir | 0o755)
			_, err := zw.CreateHeader(hdr)
			require.NoError(t, err)
			continue
		}
		mode := os.FileMode(e.mode)
		if mode == 0 {
			mode = 0o644
		}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		require.NoError(t, err)
		_, err = w.Write([]byte(e.body))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func buildGzipBytes(t *testing.T, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	_, err := gzw.Write([]byte(body))
	require.NoError(t, err)
	require.NoError(t, gzw.Close())
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// TestInstallDirectArtifactsAllFourTools verifies isolated sandbox installation
// with atomic staging, SHA-256 verification, symlinks, and manifest updates for
// node (tar.gz and zip), pnpm (raw binary), rust-analyzer (.gz), and starpls
// (Implements: ENV-02, ENV-03, ENV-04).
func TestInstallDirectArtifactsAllFourTools(t *testing.T) {
	t.Parallel()

	nodeTar := buildTarGzBytes(t, []archiveEntry{
		{name: "node-v22.14.0-darwin-arm64/bin/", isDir: true},
		{name: "node-v22.14.0-darwin-arm64/bin/node", body: "#!/bin/sh\necho v22.14.0\n", mode: 0o755},
		{name: "node-v22.14.0-darwin-arm64/bin/npm", body: "#!/bin/sh\necho npm\n", mode: 0o755},
		{name: "node-v22.14.0-darwin-arm64/bin/npx", body: "#!/bin/sh\necho npx\n", mode: 0o755},
		{name: "node-v22.14.0-darwin-arm64/bin/node-link", linkname: "node"},
	})
	nodeZip := buildZipBytes(t, []archiveEntry{
		{name: "node-v22.14.0-win-x64/", isDir: true},
		{name: "node-v22.14.0-win-x64/node.exe", body: "MZ-fake-node", mode: 0o755},
		{name: "node-v22.14.0-win-x64/npm.cmd", body: "@echo off\r\n\"%~dp0\\node.exe\" \"%~dp0\\node_modules\\npm\\bin\\npm-cli.js\" %*\r\n", mode: 0o755},
		{name: "node-v22.14.0-win-x64/npx.cmd", body: "@echo off\r\n\"%~dp0\\node.exe\" \"%~dp0\\node_modules\\npm\\bin\\npx-cli.js\" %*\r\n", mode: 0o755},
		{name: "node-v22.14.0-win-x64/node_modules/npm/bin/", isDir: true},
		{name: "node-v22.14.0-win-x64/node_modules/npm/bin/npm-cli.js", body: "console.log('npm');\n", mode: 0o644},
	})
	pnpmBin := []byte("#!/bin/sh\necho 9.15.4\n")
	raGz := buildGzipBytes(t, "#!/bin/sh\necho rust-analyzer\n")
	starplsBin := []byte("#!/bin/sh\necho starpls\n")

	assets := map[string][]byte{
		"/node-v22.14.0-darwin-arm64.tar.gz": nodeTar,
		"/SHASUMS256.txt":                    []byte(fmt.Sprintf("%s  node-v22.14.0-darwin-arm64.tar.gz\n", sha256Hex(nodeTar))),
		"/node-v22.14.0-win-x64.zip":         nodeZip,
		"/pnpm-macos-arm64":                  pnpmBin,
		"/pnpm.sha256":                       []byte(sha256Hex(pnpmBin) + "\n"),
		"/rust-analyzer-aarch64.gz":          raGz,
		"/starpls-darwin-arm64":              starplsBin,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := assets[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)

	fixedTime := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	t.Run("darwin direct tools", func(t *testing.T) {
		t.Parallel()
		cfg, toolsDir, binDir := testSandboxConfig(t, boolPtr(true), nil)
		mgr := &Manager{
			HTTPClient: srv.Client(),
			OS:         "darwin",
			Arch:       "arm64",
			Now:        func() time.Time { return fixedTime },
			LookPath:   func(string) (string, error) { return "", errors.New("not on path") },
			DownloadURLFunc: func(spec ToolSpec, _ string, _ string, _ string) (string, string, error) {
				switch spec.ID {
				case ToolNode:
					return srv.URL + "/node-v22.14.0-darwin-arm64.tar.gz", srv.URL + "/SHASUMS256.txt", nil
				case ToolPnpm:
					return srv.URL + "/pnpm-macos-arm64", srv.URL + "/pnpm.sha256", nil
				case ToolRustAnalyzer:
					return srv.URL + "/rust-analyzer-aarch64.gz", "", nil
				case ToolStarpls:
					return srv.URL + "/starpls-darwin-arm64", "", nil
				default:
					return "", "", errors.New("unexpected")
				}
			},
		}

		cases := []struct {
			tool       ToolID
			ver        string
			wantVer    string
			wantVerify bool
			extraLinks []string
		}{
			{tool: ToolNode, ver: "", wantVer: "22.14.0", wantVerify: true, extraLinks: []string{"npm", "npx"}},
			{tool: ToolPnpm, ver: "9.15.4", wantVer: "9.15.4", wantVerify: true},
			{tool: ToolRustAnalyzer, ver: "2025-01-06", wantVer: "2025-01-06"},
			{tool: ToolStarpls, ver: "0.1.22", wantVer: "0.1.22"},
		}

		for _, tc := range cases {
			var phases []InstallPhase
			state, err := mgr.Install(context.Background(), cfg, string(tc.tool), tc.ver, func(ev InstallEvent) {
				phases = append(phases, ev.Phase)
			})
			require.NoError(t, err)
			assert.Equal(t, StatusReady, state.Status)
			assert.Equal(t, SourceBlitzSandbox, state.Source)
			assert.Equal(t, tc.wantVer, state.ActiveVersion)
			assert.Contains(t, phases, PhaseDownloading)
			assert.Contains(t, phases, PhaseInstalling)
			assert.Contains(t, phases, PhaseDone)
			assert.Equal(t, tc.wantVerify, containsPhase(phases, PhaseVerifying))

			spec, _ := LookupTool(string(tc.tool))
			assert.FileExists(t, filepath.Join(binDir, spec.BinaryName))
			for _, extra := range tc.extraLinks {
				assert.FileExists(t, filepath.Join(binDir, extra))
			}
		}

		manifest := readManifest(toolsDir)
		assert.Equal(t, 1, manifest.SchemaVersion)
		assert.Equal(t, "22.14.0", manifest.Tools["node"].ActiveVersion)
		assert.Equal(t, sha256Hex(nodeTar), manifest.Tools["node"].Versions["22.14.0"].SHA256)
		assert.Equal(t, fixedTime, manifest.Tools["node"].Versions["22.14.0"].InstalledAt)
		assert.Equal(t, "9.15.4", manifest.Tools["pnpm"].ActiveVersion)
		assert.Equal(t, "2025-01-06", manifest.Tools["rust-analyzer"].ActiveVersion)
		assert.Equal(t, "0.1.22", manifest.Tools["starpls"].ActiveVersion)

		// Reinstall over existing version replaces cleanly.
		reinstalled, err := mgr.Install(context.Background(), cfg, string(ToolStarpls), "0.1.22", nil)
		require.NoError(t, err)
		assert.Equal(t, StatusReady, reinstalled.Status)

		// Uninstalling node removes companion npm and npx symlinks too.
		require.NoError(t, mgr.Uninstall(context.Background(), cfg, "node", ""))
		for _, name := range []string{"node", "npm", "npx"} {
			_, statErr := os.Lstat(filepath.Join(binDir, name))
			assert.True(t, os.IsNotExist(statErr), "%s symlink should be removed", name)
		}
	})

	t.Run("windows zip node archive", func(t *testing.T) {
		t.Parallel()
		cfg, toolsDir, binDir := testSandboxConfig(t, boolPtr(true), nil)
		mgr := &Manager{
			HTTPClient: srv.Client(),
			OS:         "windows",
			Arch:       "amd64",
			LookPath:   func(string) (string, error) { return "", errors.New("not on path") },
			DownloadURLFunc: func(ToolSpec, string, string, string) (string, string, error) {
				return srv.URL + "/node-v22.14.0-win-x64.zip", "", nil
			},
		}
		state, err := mgr.Install(context.Background(), cfg, "node", "22.14.0", nil)
		require.NoError(t, err)
		assert.Equal(t, StatusReady, state.Status)
		assert.Equal(t, SourceBlitzSandbox, state.Source)

		// Windows Node.js normalization co-locates node.exe, npm.cmd, npx.cmd, and node_modules in bin/.
		nodeBinDir := filepath.Join(toolsDir, "node", "22.14.0", "bin")
		assert.FileExists(t, filepath.Join(nodeBinDir, "node.exe"))
		assert.FileExists(t, filepath.Join(nodeBinDir, "npm.cmd"))
		assert.FileExists(t, filepath.Join(nodeBinDir, "npx.cmd"))
		assert.FileExists(t, filepath.Join(nodeBinDir, "node_modules", "npm", "bin", "npm-cli.js"))

		// All three launchers are symlinked into ~/.blitz/bin.
		assert.FileExists(t, filepath.Join(binDir, "node.exe"))
		assert.FileExists(t, filepath.Join(binDir, "npm.cmd"))
		assert.FileExists(t, filepath.Join(binDir, "npx.cmd"))

		// findNPM resolves sandboxed npm.cmd without requiring system Node.js.
		gotNPM, err := mgr.findNPM(toolsDir, binDir, true)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(binDir, "npm.cmd"), gotNPM)

		// Uninstalling node cleans up node.exe, npm.cmd, and npx.cmd symlinks.
		require.NoError(t, mgr.Uninstall(context.Background(), cfg, "node", ""))
		for _, name := range []string{"node.exe", "npm.cmd", "npx.cmd"} {
			_, statErr := os.Lstat(filepath.Join(binDir, name))
			assert.True(t, os.IsNotExist(statErr), "%s symlink should be removed", name)
		}
	})
}

// TestInstallCommandBasedTools verifies gopls, typescript-language-server,
// pyright, and r-languageserver isolated sandbox installation via fake
// CommandRunner (Implements: ENV-02, ENV-03, ENV-04).
func TestInstallCommandBasedTools(t *testing.T) {
	t.Parallel()
	cfg, toolsDir, binDir := testSandboxConfig(t, boolPtr(true), nil)

	// Pre-install sandboxed npm so npm-based installs find it inside ~/.blitz.
	sandboxNPM := filepath.Join(toolsDir, "node", "22.14.0", "bin", "npm")
	makeFakeBinary(t, sandboxNPM)
	makeFakeBinary(t, filepath.Join(toolsDir, "node", "22.14.0", "bin", "node"))
	require.NoError(t, atomicSymlink(sandboxNPM, filepath.Join(binDir, "npm")))

	var seenCmds []string
	mgr := &Manager{
		OS: "linux",
		LookPath: func(file string) (string, error) {
			switch file {
			case "go":
				return "/usr/local/bin/go", nil
			case "R":
				return "/usr/local/bin/R", nil
			case "Rscript":
				return "/usr/local/bin/Rscript", nil
			default:
				return "", errors.New("not found")
			}
		},
		CommandRunner: func(_ context.Context, name string, args []string, env []string, _ string) ([]byte, error) {
			seenCmds = append(seenCmds, name+" "+strings.Join(args, " "))
			envMap := parseEnvSlice(env)
			switch filepath.Base(name) {
			case "go":
				gobin := envMap["GOBIN"]
				require.NotEmpty(t, gobin)
				makeFakeBinary(t, filepath.Join(gobin, "gopls"))
				return []byte("installed"), nil
			case "npm":
				prefixIdx := -1
				for i, a := range args {
					if a == "--prefix" && i+1 < len(args) {
						prefixIdx = i + 1
						break
					}
				}
				require.Greater(t, prefixIdx, 0)
				prefix := args[prefixIdx]
				joined := strings.Join(args, " ")
				switch {
				case strings.Contains(joined, "pyright"):
					makeFakeBinary(t, filepath.Join(prefix, "node_modules", ".bin", "pyright-langserver"))
				case strings.Contains(joined, "typescript-language-server"):
					makeFakeBinary(t, filepath.Join(prefix, "node_modules", ".bin", "typescript-language-server"))
				case strings.Contains(joined, "typescript@"):
					makeFakeBinary(t, filepath.Join(prefix, "node_modules", ".bin", "tsc"))
				}
				return []byte("added 1 package"), nil
			case "Rscript":
				rLib := envMap["R_LIBS_USER"]
				require.NotEmpty(t, rLib)
				writeWorkspaceFile(t, rLib, "languageserver/DESCRIPTION", "Package: languageserver\nVersion: 0.3.16\n")
				return []byte("DONE (languageserver)"), nil
			default:
				return nil, fmt.Errorf("unexpected command %s", name)
			}
		},
	}

	// gopls
	goState, err := mgr.Install(context.Background(), cfg, "gopls", "0.16.2", nil)
	require.NoError(t, err)
	assert.Equal(t, StatusReady, goState.Status)
	assert.Equal(t, SourceBlitzSandbox, goState.Source)
	assert.FileExists(t, filepath.Join(binDir, "gopls"))

	// typescript-language-server (without typescript pin or manifest -> unpinned "typescript")
	tsState, err := mgr.Install(context.Background(), cfg, "typescript-language-server", "4.3.3", nil)
	require.NoError(t, err)
	assert.Equal(t, StatusReady, tsState.Status)
	assert.FileExists(t, filepath.Join(binDir, "typescript-language-server"))

	// standalone typescript
	tscState, err := mgr.Install(context.Background(), cfg, "typescript", "5.8.3", nil)
	require.NoError(t, err)
	assert.Equal(t, StatusReady, tscState.Status)
	assert.Equal(t, SourceBlitzSandbox, tscState.Source)
	assert.Equal(t, "5.8.3", tscState.ActiveVersion)
	assert.FileExists(t, filepath.Join(binDir, "tsc"))

	// pyright
	pyState, err := mgr.Install(context.Background(), cfg, "pyright", "1.1.390", nil)
	require.NoError(t, err)
	assert.Equal(t, StatusReady, pyState.Status)
	assert.FileExists(t, filepath.Join(binDir, "pyright-langserver"))

	// r-languageserver
	rState, err := mgr.Install(context.Background(), cfg, "r-languageserver", "0.3.16", nil)
	require.NoError(t, err)
	assert.Equal(t, StatusReady, rState.Status)
	assert.Equal(t, SourceBlitzSandbox, rState.Source)
	assert.FileExists(t, filepath.Join(toolsDir, "r-libs", "languageserver", "DESCRIPTION"))

	require.Len(t, seenCmds, 5)
	assert.Contains(t, seenCmds[0], "golang.org/x/tools/gopls@v0.16.2")
	assert.Contains(t, seenCmds[1], "typescript-language-server@4.3.3 typescript")
	assert.NotContains(t, seenCmds[1], "typescript@5")
	assert.Contains(t, seenCmds[2], "typescript@5.8.3")
	assert.Contains(t, seenCmds[3], "pyright@1.1.390")
	assert.Contains(t, seenCmds[4], `install.packages("languageserver"`)

	t.Run("windows npm.cmd discovery and pyright-langserver.cmd linking", func(t *testing.T) {
		t.Parallel()
		winCfg, winToolsDir, winBinDir := testSandboxConfig(t, boolPtr(true), nil)

		// Install sandboxed Windows node.exe + npm.cmd.
		sandboxNodeExe := filepath.Join(winToolsDir, "node", "22.14.0", "bin", "node.exe")
		sandboxNPMCmd := filepath.Join(winToolsDir, "node", "22.14.0", "bin", "npm.cmd")
		makeFakeBinary(t, sandboxNodeExe)
		makeFakeBinary(t, sandboxNPMCmd)
		require.NoError(t, atomicSymlink(sandboxNodeExe, filepath.Join(winBinDir, "node.exe")))
		require.NoError(t, atomicSymlink(sandboxNPMCmd, filepath.Join(winBinDir, "npm.cmd")))

		var executedNames []string
		winMgr := &Manager{
			OS: "windows",
			LookPath: func(string) (string, error) {
				return "", errors.New("not on system path")
			},
			CommandRunner: func(_ context.Context, name string, args []string, _ []string, _ string) ([]byte, error) {
				executedNames = append(executedNames, name)
				prefixIdx := -1
				for i, a := range args {
					if a == "--prefix" && i+1 < len(args) {
						prefixIdx = i + 1
						break
					}
				}
				require.Greater(t, prefixIdx, 0)
				prefix := args[prefixIdx]
				// Simulate real Windows npm producing both extensionless POSIX shim and .cmd launcher.
				makeFakeBinary(t, filepath.Join(prefix, "node_modules", ".bin", "pyright-langserver"))
				makeFakeBinary(t, filepath.Join(prefix, "node_modules", ".bin", "pyright-langserver.cmd"))
				return []byte("added 1 package"), nil
			},
		}

		pyState, err := winMgr.Install(context.Background(), winCfg, "pyright", "1.1.390", nil)
		require.NoError(t, err)
		assert.Equal(t, StatusReady, pyState.Status)
		assert.Equal(t, SourceBlitzSandbox, pyState.Source)
		assert.Equal(t, filepath.Join(winToolsDir, "pyright", "1.1.390", "bin", "pyright-langserver.cmd"), pyState.BinaryPath)
		assert.FileExists(t, filepath.Join(winBinDir, "pyright-langserver.cmd"))
		unpinnedPath, unpinnedSrc := winMgr.ResolvePath("pyright", t.TempDir(), winCfg)
		assert.Equal(t, filepath.Join(winBinDir, "pyright-langserver.cmd"), unpinnedPath)
		assert.Equal(t, SourceBlitzSandbox, unpinnedSrc)
		require.Len(t, executedNames, 1)
		assert.Equal(t, filepath.Join(winBinDir, "npm.cmd"), executedNames[0])

		// Uninstall cleans up pyright-langserver.cmd symlink.
		require.NoError(t, winMgr.Uninstall(context.Background(), winCfg, "pyright", ""))
		_, statErr := os.Lstat(filepath.Join(winBinDir, "pyright-langserver.cmd"))
		assert.True(t, os.IsNotExist(statErr))

		// System PATH fallback discovers npm.cmd via lookExecutable("npm").
		sysCfg, sysToolsDir, sysBinDir := testSandboxConfig(t, boolPtr(true), nil)
		sysMgr := &Manager{
			OS: "windows",
			LookPath: func(file string) (string, error) {
				if file == "npm.cmd" {
					return `C:\Program Files\nodejs\npm.cmd`, nil
				}
				return "", errors.New("not found")
			},
		}
		sysNPM, err := sysMgr.findNPM(sysToolsDir, sysBinDir, preferSandboxEnabled(sysCfg))
		require.NoError(t, err)
		assert.Equal(t, `C:\Program Files\nodejs\npm.cmd`, sysNPM)
	})
}

// TestInstallSecurityAndErrorPaths verifies zip-slip protection, symlink escape
// protection, SHA-256 mismatch rejection, HTTP errors, validation errors, and
// missing prerequisite handling (Implements: ENV-02, ENV-03, ENV-04).
func TestInstallSecurityAndErrorPaths(t *testing.T) {
	t.Parallel()

	zipSlipTar := buildTarGzBytes(t, []archiveEntry{
		{name: "node-v22/../../evil.txt", body: "pwned", mode: 0o644},
	})
	symlinkEscapeTar := buildTarGzBytes(t, []archiveEntry{
		{name: "node-v22/bin/evil", linkname: "../../../../etc/passwd"},
	})
	zipSlipZip := buildZipBytes(t, []archiveEntry{
		{name: "node-v22/../../evil.exe", body: "pwned", mode: 0o755},
	})
	validBin := []byte("#!/bin/sh\necho ok\n")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zipslip.tar.gz":
			_, _ = w.Write(zipSlipTar)
		case "/symlink-escape.tar.gz":
			_, _ = w.Write(symlinkEscapeTar)
		case "/zipslip.zip":
			_, _ = w.Write(zipSlipZip)
		case "/starpls":
			_, _ = w.Write(validBin)
		case "/bad.sha256":
			_, _ = w.Write([]byte(strings.Repeat("0", 64) + "\n"))
		case "/missing":
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	cases := []struct {
		name     string
		toolID   string
		version  string
		cancel   bool
		urlFn    func(ToolSpec, string, string, string) (string, string, error)
		wantErr  string
		osName   string
		lookPath func(string) (string, error)
	}{
		{
			name:    "unknown tool rejected",
			toolID:  "nonexistent",
			version: "1.0.0",
			wantErr: "unknown tool",
		},
		{
			name:    "path traversal version rejected",
			toolID:  "starpls",
			version: "../evil",
			wantErr: "path traversal",
		},
		{
			name:    "canceled context rejected",
			toolID:  "starpls",
			version: "0.1.22",
			cancel:  true,
			wantErr: context.Canceled.Error(),
		},
		{
			name:    "HTTP 404 rejected",
			toolID:  "starpls",
			version: "0.1.22",
			urlFn:   func(ToolSpec, string, string, string) (string, string, error) { return srv.URL + "/missing", "", nil },
			wantErr: "unexpected HTTP status 404",
		},
		{
			name:    "SHA-256 mismatch rejected",
			toolID:  "starpls",
			version: "0.1.22",
			urlFn: func(ToolSpec, string, string, string) (string, string, error) {
				return srv.URL + "/starpls", srv.URL + "/bad.sha256", nil
			},
			wantErr: "checksum mismatch",
		},
		{
			name:    "tar.gz zip-slip rejected",
			toolID:  "node",
			version: "22.14.0",
			urlFn: func(ToolSpec, string, string, string) (string, string, error) {
				return srv.URL + "/zipslip.tar.gz", "", nil
			},
			wantErr: "path traversal",
		},
		{
			name:    "tar.gz symlink escape rejected",
			toolID:  "node",
			version: "22.14.0",
			urlFn: func(ToolSpec, string, string, string) (string, string, error) {
				return srv.URL + "/symlink-escape.tar.gz", "", nil
			},
			wantErr: "escapes target directory",
		},
		{
			name:    "zip zip-slip rejected",
			toolID:  "node",
			version: "22.14.0",
			osName:  "windows",
			urlFn: func(ToolSpec, string, string, string) (string, string, error) {
				return srv.URL + "/zipslip.zip", "", nil
			},
			wantErr: "path traversal",
		},
		{
			name:     "gopls missing go prerequisite",
			toolID:   "gopls",
			version:  "0.16.2",
			lookPath: func(string) (string, error) { return "", errors.New("not found") },
			wantErr:  "go prerequisite not found",
		},
		{
			name:     "pyright missing npm prerequisite",
			toolID:   "pyright",
			version:  "1.1.390",
			lookPath: func(string) (string, error) { return "", errors.New("not found") },
			wantErr:  "npm prerequisite not found",
		},
		{
			name:     "r-languageserver missing Rscript prerequisite",
			toolID:   "r-languageserver",
			version:  "0.3.16",
			lookPath: func(string) (string, error) { return "", errors.New("not found") },
			wantErr:  "missing Rscript prerequisite",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, toolsDir, _ := testSandboxConfig(t, boolPtr(true), nil)
			mgr := &Manager{
				HTTPClient:      srv.Client(),
				OS:              tc.osName,
				DownloadURLFunc: tc.urlFn,
				LookPath:        tc.lookPath,
			}
			ctx := context.Background()
			if tc.cancel {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			var gotFailed bool
			_, err := mgr.Install(ctx, cfg, tc.toolID, tc.version, func(ev InstallEvent) {
				if ev.Phase == PhaseFailed {
					gotFailed = true
				}
			})
			require.ErrorContains(t, err, tc.wantErr)
			assert.True(t, gotFailed)

			// Staging directory must not leave any partial tool install behind.
			_, statErr := os.Stat(filepath.Join(toolsDir, tc.toolID, tc.version))
			assert.True(t, os.IsNotExist(statErr))
		})
	}
}

// TestUninstallVersionsAndFallback verifies uninstalling a single version
// promotes a remaining version, uninstalling all versions cleans symlinks and
// manifest entries, and invalid requests fail cleanly (Implements: ENV-02, ENV-04).
func TestUninstallVersionsAndFallback(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("#!/bin/sh\necho ok\n"))
	}))
	t.Cleanup(srv.Close)

	cfg, toolsDir, binDir := testSandboxConfig(t, boolPtr(true), nil)
	mgr := &Manager{
		HTTPClient: srv.Client(),
		OS:         "linux",
		LookPath: func(file string) (string, error) {
			if file == "R" || file == "Rscript" {
				return "/usr/local/bin/" + file, nil
			}
			return "", errors.New("not found")
		},
		DownloadURLFunc: func(ToolSpec, string, string, string) (string, string, error) {
			return srv.URL + "/starpls", "", nil
		},
		CommandRunner: func(_ context.Context, _ string, _ []string, env []string, _ string) ([]byte, error) {
			rLib := parseEnvSlice(env)["R_LIBS_USER"]
			writeWorkspaceFile(t, rLib, "languageserver/DESCRIPTION", "Package: languageserver\nVersion: 0.3.16\n")
			return []byte("ok"), nil
		},
	}

	_, err := mgr.Install(context.Background(), cfg, "starpls", "0.1.20", nil)
	require.NoError(t, err)
	_, err = mgr.Install(context.Background(), cfg, "starpls", "0.1.22", nil)
	require.NoError(t, err)

	// Uninstall 0.1.22 -> symlink falls back to 0.1.20 and manifest updates active version.
	require.NoError(t, mgr.Uninstall(context.Background(), cfg, "starpls", "0.1.22"))
	linkTarget, err := os.Readlink(filepath.Join(binDir, "starpls"))
	require.NoError(t, err)
	assert.Contains(t, linkTarget, "0.1.20")

	manifest := readManifest(toolsDir)
	assert.Equal(t, "0.1.20", manifest.Tools["starpls"].ActiveVersion)
	_, hasRemoved := manifest.Tools["starpls"].Versions["0.1.22"]
	assert.False(t, hasRemoved)

	// Uninstall remaining version -> removes symlink and manifest entry.
	require.NoError(t, mgr.Uninstall(context.Background(), cfg, "starpls", "0.1.20"))
	_, statErr := os.Lstat(filepath.Join(binDir, "starpls"))
	assert.True(t, os.IsNotExist(statErr))
	manifest = readManifest(toolsDir)
	_, exists := manifest.Tools["starpls"]
	assert.False(t, exists)

	// Uninstall all versions of r-languageserver cleans r-libs symlink.
	_, err = mgr.Install(context.Background(), cfg, "r-languageserver", "0.3.16", nil)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(toolsDir, "r-libs", "languageserver", "DESCRIPTION"))
	require.NoError(t, mgr.Uninstall(context.Background(), cfg, "r-languageserver", ""))
	_, statErr = os.Lstat(filepath.Join(toolsDir, "r-libs", "languageserver"))
	assert.True(t, os.IsNotExist(statErr))

	// Error cases.
	require.ErrorContains(t, mgr.Uninstall(context.Background(), cfg, "unknown", "1.0.0"), "unknown tool")
	require.ErrorContains(t, mgr.Uninstall(context.Background(), cfg, "starpls", "../bad"), "path traversal")
	require.ErrorContains(t, mgr.Uninstall(context.Background(), cfg, "starpls", "9.9.9"), "is not installed")
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, mgr.Uninstall(canceled, cfg, "starpls", ""), context.Canceled)
}

// TestInstallConcurrencyAndSerialization verifies per-tool mutex serialization
// and race-free concurrent installs of distinct tools updating manifest.json
// (Implements: ENV-02, ENV-03).
func TestInstallConcurrencyAndSerialization(t *testing.T) {
	t.Parallel()

	var inFlightSame atomic.Int32
	var maxSame atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/starpls" {
			cur := inFlightSame.Add(1)
			for {
				prev := maxSame.Load()
				if cur <= prev || maxSame.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			inFlightSame.Add(-1)
		}
		_, _ = w.Write([]byte("#!/bin/sh\necho ok\n"))
	}))
	t.Cleanup(srv.Close)

	cfg, toolsDir, _ := testSandboxConfig(t, boolPtr(true), nil)
	mgr := &Manager{
		HTTPClient: srv.Client(),
		OS:         "linux",
		LookPath:   func(string) (string, error) { return "", errors.New("not found") },
		DownloadURLFunc: func(spec ToolSpec, _ string, _ string, _ string) (string, string, error) {
			return srv.URL + "/" + string(spec.ID), "", nil
		},
	}

	// 1. Concurrent installs of the SAME tool must serialize (max concurrency == 1).
	const sameWorkers = 4
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, sameWorkers+2)

	for i := range sameWorkers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := mgr.Install(context.Background(), cfg, "starpls", fmt.Sprintf("0.1.%d", idx), nil)
			errs <- err
		}(i)
	}
	// 2. Concurrent installs of DIFFERENT tools update manifest.json without losing updates.
	for _, tool := range []ToolID{ToolPnpm} {
		wg.Add(1)
		go func(id ToolID) {
			defer wg.Done()
			<-start
			_, err := mgr.Install(context.Background(), cfg, string(id), "9.15.4", nil)
			errs <- err
		}(tool)
	}

	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, int32(1), maxSame.Load(), "same-tool installs must serialize via per-tool mutex")

	manifest := readManifest(toolsDir)
	assert.Len(t, manifest.Tools["starpls"].Versions, sameWorkers)
	assert.Equal(t, "9.15.4", manifest.Tools["pnpm"].ActiveVersion)
}

// TestInstallCommandFailuresAndManagerDefaults verifies command failure error
// reporting, missing produced binaries, findNPM fallback, and default Manager
// seams (Implements: ENV-02, ENV-03).
func TestInstallCommandFailuresAndManagerDefaults(t *testing.T) {
	t.Parallel()

	// Default Manager seams work cleanly.
	defMgr := NewManager()
	assert.NotNil(t, defMgr.httpClient())
	assert.False(t, defMgr.now().IsZero())
	out, err := defMgr.runCommand(context.Background(), "/bin/sh", []string{"-c", "echo $TEST_VAR"}, []string{"TEST_VAR=hello"}, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, "hello", strings.TrimSpace(string(out)))

	// setEnvVar replaces existing key as well as appends missing key.
	replaced := setEnvVar([]string{"GOBIN=/old", "A=1"}, "GOBIN", "/new")
	assert.Equal(t, []string{"GOBIN=/new", "A=1"}, replaced)

	// Command failure and missing output binary checks.
	cases := []struct {
		name    string
		toolID  string
		cmdErr  error
		wantErr string
	}{
		{name: "gopls command failure", toolID: "gopls", cmdErr: errors.New("boom"), wantErr: "go install gopls@latest failed"},
		{name: "gopls missing binary", toolID: "gopls", wantErr: "without producing gopls"},
		{name: "pyright command failure", toolID: "pyright", cmdErr: errors.New("boom"), wantErr: "npm install pyright failed"},
		{name: "pyright missing binary", toolID: "pyright", wantErr: "without producing pyright-langserver"},
		{name: "r-languageserver command failure", toolID: "r-languageserver", cmdErr: errors.New("boom"), wantErr: "running Rscript"},
		{name: "r-languageserver missing pkg", toolID: "r-languageserver", wantErr: "missing R languageserver package"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, _, _ := testSandboxConfig(t, boolPtr(false), nil)
			mgr := &Manager{
				OS:       "linux",
				LookPath: func(file string) (string, error) { return "/usr/bin/" + file, nil },
				CommandRunner: func(context.Context, string, []string, []string, string) ([]byte, error) {
					return []byte("err-detail"), tc.cmdErr
				},
			}
			_, err := mgr.Install(context.Background(), cfg, tc.toolID, "", nil)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}

	// findNPM falls back to sandbox when PreferSandbox is false and system npm is absent.
	cfgOff, toolsDir, binDir := testSandboxConfig(t, boolPtr(false), nil)
	sandboxNPM := filepath.Join(toolsDir, "node", "22.14.0", "bin", "npm")
	makeFakeBinary(t, sandboxNPM)
	mgrOff := &Manager{
		OS:       "linux",
		LookPath: func(string) (string, error) { return "", errors.New("missing") },
	}
	gotNPM, err := mgrOff.findNPM(toolsDir, binDir, preferSandboxEnabled(cfgOff))
	require.NoError(t, err)
	assert.Equal(t, sandboxNPM, gotNPM)

	// Archive missing expected binary and checksum HTTP 404 errors.
	emptyTar := buildTarGzBytes(t, []archiveEntry{{name: "node-v22/README.txt", body: "hi"}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/empty.tar.gz":
			_, _ = w.Write(emptyTar)
		case "/bin":
			_, _ = w.Write([]byte("ok"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	cfg, _, _ := testSandboxConfig(t, boolPtr(true), nil)
	badArchiveMgr := &Manager{
		HTTPClient: srv.Client(),
		OS:         "linux",
		DownloadURLFunc: func(ToolSpec, string, string, string) (string, string, error) {
			return srv.URL + "/empty.tar.gz", "", nil
		},
	}
	_, err = badArchiveMgr.Install(context.Background(), cfg, "node", "22.14.0", nil)
	require.ErrorContains(t, err, "was not produced")

	badChecksumMgr := &Manager{
		HTTPClient: srv.Client(),
		OS:         "linux",
		DownloadURLFunc: func(ToolSpec, string, string, string) (string, string, error) {
			return srv.URL + "/bin", srv.URL + "/missing.sha256", nil
		},
	}
	_, err = badChecksumMgr.Install(context.Background(), cfg, "starpls", "0.1.22", nil)
	require.ErrorContains(t, err, "unexpected HTTP status 404")
}

// TestDefaultDownloadURLsAndManifestRecovery verifies platform download URL
// generation for all direct-download tools and damaged manifest quarantine
// recovery (Implements: ENV-02, ENV-03).
func TestDefaultDownloadURLsAndManifestRecovery(t *testing.T) {
	t.Parallel()
	const nodeChecksumURL = "https://nodejs.org/dist/v22.14.0/SHASUMS256.txt"
	cases := []struct {
		name         string
		tool         ToolID
		ver          string
		goos         string
		goarch       string
		wantArchive  string
		wantChecksum string
		wantErr      string
	}{
		{
			name:         "node darwin arm64",
			tool:         ToolNode,
			ver:          "22.14.0",
			goos:         "darwin",
			goarch:       "arm64",
			wantArchive:  "https://nodejs.org/dist/v22.14.0/node-v22.14.0-darwin-arm64.tar.gz",
			wantChecksum: nodeChecksumURL,
		},
		{
			name:         "node linux amd64",
			tool:         ToolNode,
			ver:          "22.14.0",
			goos:         "linux",
			goarch:       "amd64",
			wantArchive:  "https://nodejs.org/dist/v22.14.0/node-v22.14.0-linux-x64.tar.gz",
			wantChecksum: nodeChecksumURL,
		},
		{
			name:         "node windows amd64",
			tool:         ToolNode,
			ver:          "22.14.0",
			goos:         "windows",
			goarch:       "amd64",
			wantArchive:  "https://nodejs.org/dist/v22.14.0/node-v22.14.0-win-x64.zip",
			wantChecksum: nodeChecksumURL,
		},
		{
			name:    "node unsupported platform",
			tool:    ToolNode,
			ver:     "22.14.0",
			goos:    "linux",
			goarch:  "riscv64",
			wantErr: "unsupported node platform",
		},
		{
			name:        "pnpm pinned darwin arm64",
			tool:        ToolPnpm,
			ver:         "9.15.4",
			goos:        "darwin",
			goarch:      "arm64",
			wantArchive: "https://github.com/pnpm/pnpm/releases/download/v9.15.4/pnpm-macos-arm64",
		},
		{
			name:        "pnpm latest linux amd64",
			tool:        ToolPnpm,
			ver:         "latest",
			goos:        "linux",
			goarch:      "amd64",
			wantArchive: "https://github.com/pnpm/pnpm/releases/latest/download/pnpm-linuxstatic-x64",
		},
		{
			name:        "pnpm windows amd64",
			tool:        ToolPnpm,
			ver:         "9.15.4",
			goos:        "windows",
			goarch:      "amd64",
			wantArchive: "https://github.com/pnpm/pnpm/releases/download/v9.15.4/pnpm-win-x64.exe",
		},
		{
			name:        "rust-analyzer latest darwin arm64",
			tool:        ToolRustAnalyzer,
			ver:         "latest",
			goos:        "darwin",
			goarch:      "arm64",
			wantArchive: "https://github.com/rust-lang/rust-analyzer/releases/latest/download/rust-analyzer-aarch64-apple-darwin.gz",
		},
		{
			name:        "rust-analyzer pinned windows amd64",
			tool:        ToolRustAnalyzer,
			ver:         "2025-01-06",
			goos:        "windows",
			goarch:      "amd64",
			wantArchive: "https://github.com/rust-lang/rust-analyzer/releases/download/2025-01-06/rust-analyzer-x86_64-pc-windows-msvc.zip",
		},
		{
			name:        "starpls latest linux amd64",
			tool:        ToolStarpls,
			ver:         "latest",
			goos:        "linux",
			goarch:      "amd64",
			wantArchive: "https://github.com/withered-magic/starpls/releases/latest/download/starpls-linux-amd64",
		},
		{
			name:        "starpls pinned darwin arm64",
			tool:        ToolStarpls,
			ver:         "0.1.22",
			goos:        "darwin",
			goarch:      "arm64",
			wantArchive: "https://github.com/withered-magic/starpls/releases/download/v0.1.22/starpls-darwin-arm64",
		},
		{
			name:    "starpls unsupported platform",
			tool:    ToolStarpls,
			ver:     "0.1.22",
			goos:    "freebsd",
			goarch:  "amd64",
			wantErr: "unsupported withered-magic/starpls platform",
		},
		{
			name:    "gopls has no direct download URL",
			tool:    ToolGopls,
			ver:     "latest",
			goos:    "linux",
			goarch:  "amd64",
			wantErr: "no direct download URL",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec, ok := LookupTool(string(tc.tool))
			require.True(t, ok)
			gotArchive, gotChecksum, err := defaultDownloadURL(spec, tc.ver, tc.goos, tc.goarch)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantArchive, gotArchive)
			assert.Equal(t, tc.wantChecksum, gotChecksum)
		})
	}

	// Damaged manifest.json is quarantined and replaced cleanly.
	toolsDir := t.TempDir()
	require.NoError(t, os.WriteFile(manifestPath(toolsDir), []byte("{corrupt"), 0o644))
	manifest := readManifest(toolsDir)
	assert.Equal(t, 1, manifest.SchemaVersion)
	assert.Empty(t, manifest.Tools)
	assert.FileExists(t, manifestPath(toolsDir)+".damaged")
}

func containsPhase(phases []InstallPhase, target InstallPhase) bool {
	for _, p := range phases {
		if p == target {
			return true
		}
	}
	return false
}

// TestResolveCommandInvocation verifies Windows .cmd/.bat wrapping via ComSpec
// /d /c and symlink target resolution (Implements: ENV-02, ENV-03).
func TestResolveCommandInvocation(t *testing.T) {
	t.Setenv("ComSpec", `C:\Windows\System32\cmd.exe`)

	tmpDir := t.TempDir()
	realCmd := filepath.Join(tmpDir, "real", "npm.cmd")
	makeFakeBinary(t, realCmd)
	linkCmd := filepath.Join(tmpDir, "bin", "npm.cmd")
	require.NoError(t, atomicSymlink(realCmd, linkCmd))
	resolvedRealCmd, err := filepath.EvalSymlinks(linkCmd)
	require.NoError(t, err)

	cases := []struct {
		name     string
		bin      string
		args     []string
		goos     string
		wantBin  string
		wantArgs []string
	}{
		{
			name:     "linux leaves cmd path untouched",
			bin:      "/tmp/npm.cmd",
			args:     []string{"install"},
			goos:     "linux",
			wantBin:  "/tmp/npm.cmd",
			wantArgs: []string{"install"},
		},
		{
			name:     "windows exe runs directly",
			bin:      `C:\tools\node.exe`,
			args:     []string{"--version"},
			goos:     "windows",
			wantBin:  `C:\tools\node.exe`,
			wantArgs: []string{"--version"},
		},
		{
			name:     "windows cmd wrapped with ComSpec /d /c",
			bin:      `C:\tools\npm.cmd`,
			args:     []string{"install", "pyright"},
			goos:     "windows",
			wantBin:  `C:\Windows\System32\cmd.exe`,
			wantArgs: []string{"/d", "/c", `C:\tools\npm.cmd`, "install", "pyright"},
		},
		{
			name:     "windows uppercase BAT wrapped case-insensitively",
			bin:      `C:\tools\RUN.BAT`,
			args:     []string{"--flag"},
			goos:     "windows",
			wantBin:  `C:\Windows\System32\cmd.exe`,
			wantArgs: []string{"/d", "/c", `C:\tools\RUN.BAT`, "--flag"},
		},
		{
			name:     "windows symlinked cmd resolves target for %~dp0",
			bin:      linkCmd,
			args:     []string{"--version"},
			goos:     "windows",
			wantBin:  `C:\Windows\System32\cmd.exe`,
			wantArgs: []string{"/d", "/c", resolvedRealCmd, "--version"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotBin, gotArgs := resolveCommandInvocation(tc.bin, tc.args, tc.goos)
			assert.Equal(t, tc.wantBin, gotBin)
			assert.Equal(t, tc.wantArgs, gotArgs)
		})
	}
}

// TestCompanionTypeScriptPackage verifies companionTypeScriptPackage selects
// the companion TypeScript npm spec from config versions, then manifest active
// version, then unpinned "typescript" (Implements: ENV-02, ENV-04).
func TestCompanionTypeScriptPackage(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		versions       map[string]string
		manifestActive string
		want           string
	}{
		{
			name:           "explicit typescript pin wins over manifest",
			versions:       map[string]string{"typescript": "5.8.3"},
			manifestActive: "5.6.2",
			want:           "typescript@5.8.3",
		},
		{
			name:           "ts alias pin wins over manifest",
			versions:       map[string]string{"ts": "v5.9.0"},
			manifestActive: "5.6.2",
			want:           "typescript@5.9.0",
		},
		{
			name:           "case-insensitive TS key works",
			versions:       map[string]string{"TS": "5.8.1"},
			manifestActive: "5.6.2",
			want:           "typescript@5.8.1",
		},
		{
			name:           "invalid config pin falls back to manifest",
			versions:       map[string]string{"typescript": "../bad"},
			manifestActive: "5.7.2",
			want:           "typescript@5.7.2",
		},
		{
			name:           "manifest active version used when unpinned",
			manifestActive: "5.7.2",
			want:           "typescript@5.7.2",
		},
		{
			name: "unpinned typescript when neither config nor manifest sets one",
			want: "typescript",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, toolsDir, _ := testSandboxConfig(t, boolPtr(true), tc.versions)
			if tc.manifestActive != "" {
				require.NoError(t, writeManifest(toolsDir, Manifest{
					SchemaVersion: 1,
					Tools: map[string]ManifestTool{
						string(ToolTypeScript): {
							ActiveVersion: tc.manifestActive,
							Versions: map[string]ManifestVersion{
								tc.manifestActive: {Path: filepath.Join(toolsDir, "typescript", tc.manifestActive)},
							},
						},
					},
				}))
			}
			got := companionTypeScriptPackage(cfg, toolsDir)
			assert.Equal(t, tc.want, got)
			assert.NotEqual(t, "typescript@5", got)
		})
	}
}

// TestInstallTypeScriptCompanionResolution verifies ToolTypeScriptLS selects
// its companion typescript package from [toolchain.versions] ("typescript" or
// "ts"), else ~/.blitz/tools/manifest.json active version, else unpinned
// "typescript" without any hardcoded major version (Implements: ENV-02, ENV-04).
func TestInstallTypeScriptCompanionResolution(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name            string
		versions        map[string]string
		manifestActive  string
		wantTSCompanion string
	}{
		{
			name:            "explicit typescript pin wins",
			versions:        map[string]string{"typescript": "5.8.3"},
			manifestActive:  "5.6.2",
			wantTSCompanion: "typescript@5.8.3",
		},
		{
			name:            "ts alias pin wins",
			versions:        map[string]string{"ts": "v5.9.0"},
			manifestActive:  "5.6.2",
			wantTSCompanion: "typescript@5.9.0",
		},
		{
			name:            "manifest active version used when unpinned in config",
			manifestActive:  "5.7.2",
			wantTSCompanion: "typescript@5.7.2",
		},
		{
			name:            "unpinned typescript when neither config nor manifest sets one",
			wantTSCompanion: "typescript",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, toolsDir, binDir := testSandboxConfig(t, boolPtr(true), tc.versions)

			sandboxNPM := filepath.Join(toolsDir, "node", "22.14.0", "bin", "npm")
			makeFakeBinary(t, sandboxNPM)
			makeFakeBinary(t, filepath.Join(toolsDir, "node", "22.14.0", "bin", "node"))
			require.NoError(t, atomicSymlink(sandboxNPM, filepath.Join(binDir, "npm")))

			if tc.manifestActive != "" {
				require.NoError(t, writeManifest(toolsDir, Manifest{
					SchemaVersion: 1,
					Tools: map[string]ManifestTool{
						string(ToolTypeScript): {
							ActiveVersion: tc.manifestActive,
							Versions: map[string]ManifestVersion{
								tc.manifestActive: {Path: filepath.Join(toolsDir, "typescript", tc.manifestActive)},
							},
						},
					},
				}))
			}

			var npmArgs []string
			mgr := &Manager{
				OS:       "linux",
				LookPath: func(string) (string, error) { return "", errors.New("not found") },
				CommandRunner: func(_ context.Context, _ string, args []string, _ []string, _ string) ([]byte, error) {
					npmArgs = append([]string(nil), args...)
					for i, a := range args {
						if a == "--prefix" && i+1 < len(args) {
							makeFakeBinary(t, filepath.Join(args[i+1], "node_modules", ".bin", "typescript-language-server"))
							break
						}
					}
					return []byte("added 2 packages"), nil
				},
			}

			state, err := mgr.Install(context.Background(), cfg, string(ToolTypeScriptLS), "4.3.3", nil)
			require.NoError(t, err)
			assert.Equal(t, StatusReady, state.Status)
			assert.Contains(t, npmArgs, "typescript-language-server@4.3.3")
			assert.Contains(t, npmArgs, tc.wantTSCompanion)
			assert.NotContains(t, npmArgs, "typescript@5")
		})
	}
}
