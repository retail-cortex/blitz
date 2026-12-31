// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package loginitem

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func withOS(t *testing.T, goos string) {
	t.Helper()
	old := currentGOOS
	currentGOOS = goos
	t.Cleanup(func() { currentGOOS = old })
}

func TestServiceLifecycleByOS(t *testing.T) {
	cases := []struct {
		name         string
		goos         string
		wantFirst    string
		wantReinst   []string
		wantStop     string
		wantStart    string
		wantRestart  string
		wantUninstIn string
	}{
		{
			name:         "darwin",
			goos:         "darwin",
			wantFirst:    "launchctl bootstrap",
			wantReinst:   []string{"launchctl print", "launchctl kickstart"},
			wantStop:     "launchctl bootout",
			wantStart:    "launchctl kickstart",
			wantRestart:  "launchctl kickstart -k",
			wantUninstIn: "launchctl bootout",
		},
		{
			name:         "linux",
			goos:         "linux",
			wantFirst:    "systemctl --user restart blitz.service",
			wantReinst:   []string{"systemctl --user start blitz.service"},
			wantStop:     "systemctl --user stop blitz.service",
			wantStart:    "systemctl --user start blitz.service",
			wantRestart:  "systemctl --user restart blitz.service",
			wantUninstIn: "systemctl --user daemon-reload",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withOS(t, tc.goos)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			ran := record(t)

			assert.False(t, Installed())
			require.NoError(t, Install("/opt/blitz/blitzd"))
			assert.True(t, Installed())
			assert.Contains(t, strings.Join(*ran, "; "), tc.wantFirst)

			*ran = nil
			require.NoError(t, Install("/opt/blitz/blitzd"))
			require.Len(t, *ran, len(tc.wantReinst))
			for i, prefix := range tc.wantReinst {
				assert.True(t, strings.HasPrefix((*ran)[i], prefix), "got %q", (*ran)[i])
			}

			*ran = nil
			require.NoError(t, Stop())
			assert.True(t, strings.HasPrefix((*ran)[0], tc.wantStop))

			*ran = nil
			require.NoError(t, Start())
			assert.True(t, strings.HasPrefix((*ran)[len(*ran)-1], tc.wantStart))

			*ran = nil
			require.NoError(t, Restart())
			assert.True(t, strings.HasPrefix((*ran)[len(*ran)-1], tc.wantRestart))

			*ran = nil
			require.NoError(t, Uninstall())
			assert.False(t, Installed())
			assert.Contains(t, strings.Join(*ran, "; "), tc.wantUninstIn)
		})
	}
}

func TestInstallDarwinSameBootstrapFallback(t *testing.T) {
	withOS(t, "darwin")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	old := RunSystem
	var ran []string
	RunSystem = func(name string, args ...string) error {
		cmd := name + " " + strings.Join(args, " ")
		ran = append(ran, cmd)
		if len(args) > 0 && args[0] == "print" {
			return errors.New("not loaded")
		}
		return nil
	}
	t.Cleanup(func() { RunSystem = old })

	require.NoError(t, Install("/opt/blitz/blitzd"))
	ran = nil
	require.NoError(t, Install("/opt/blitz/blitzd"))
	assert.Len(t, ran, 3)
	assert.True(t, strings.HasPrefix(ran[0], "launchctl print "))
	assert.True(t, strings.HasPrefix(ran[1], "launchctl bootout "))
	assert.True(t, strings.HasPrefix(ran[2], "launchctl bootstrap "))
}

func TestInstallLinuxFailures(t *testing.T) {
	for _, failing := range []string{"daemon-reload", "enable", "restart"} {
		t.Run(failing, func(t *testing.T) {
			withOS(t, "linux")
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			old := RunSystem
			RunSystem = func(_ string, args ...string) error {
				if strings.Contains(strings.Join(args, " "), failing) {
					return errors.New("boom: " + failing)
				}
				return nil
			}
			t.Cleanup(func() { RunSystem = old })
			assert.EqualError(t, Install("/b/blitzd"), "boom: "+failing)
		})
	}
}

func TestUnsupportedOSBranches(t *testing.T) {
	withOS(t, "plan9")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	_, err := Path()
	assert.ErrorIs(t, err, ErrUnsupported)
	assert.False(t, Installed())
	assert.ErrorIs(t, Install("/b/blitzd"), ErrUnsupported)
	assert.ErrorIs(t, Uninstall(), ErrUnsupported)
	assert.ErrorIs(t, Stop(), ErrUnsupported)
	assert.ErrorIs(t, Start(), ErrNotInstalled)
	assert.ErrorIs(t, Restart(), ErrNotInstalled)

	_, err = TrayPath()
	assert.ErrorIs(t, err, ErrUnsupported)
	assert.False(t, TrayInstalled())
	assert.ErrorIs(t, InstallTray("/b/blitz-tray"), ErrUnsupported)
	assert.ErrorIs(t, UninstallTray(), ErrUnsupported)
	assert.Empty(t, TrayProgram())
	assert.Empty(t, ServiceProgram())
}

func TestTrayByOS(t *testing.T) {
	cases := []struct {
		name    string
		goos    string
		xdg     string
		wantSub string
		wantErr error
	}{
		{name: "darwin", goos: "darwin", wantSub: "LaunchAgents/" + TrayLabel + ".plist"},
		{name: "linux default xdg", goos: "linux", xdg: "", wantSub: ".config/autostart/blitz-tray.desktop"},
		{name: "linux relative xdg", goos: "linux", xdg: "rel/cfg", wantSub: ".config/autostart/blitz-tray.desktop"},
		{name: "linux absolute xdg", goos: "linux", xdg: "/custom/xdg", wantSub: "/custom/xdg/autostart/blitz-tray.desktop"},
		{name: "windows", goos: "windows", wantErr: ErrUnsupported},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withOS(t, tc.goos)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			xdg := tc.xdg
			if xdg == "/custom/xdg" {
				xdg = filepath.Join(home, "custom-xdg")
			}
			t.Setenv("XDG_CONFIG_HOME", xdg)
			record(t)

			p, err := TrayPath()
			require.NoError(t, err)
			assert.Contains(t, p, strings.ReplaceAll(tc.wantSub, "/custom/xdg", xdg))

			installErr := InstallTray("/opt/blitz/blitz-tray")
			assert.ErrorIs(t, installErr, tc.wantErr)

			assert.Equal(t, tc.wantErr == nil, TrayInstalled())
			assert.ErrorIs(t, UninstallTray(), tc.wantErr)
			assert.False(t, TrayInstalled())
		})
	}
}

func TestInstallAndUninstallFileErrorsByOS(t *testing.T) {
	cases := []struct {
		name     string
		goos     string
		blockDir string
	}{
		{name: "darwin", goos: "darwin", blockDir: filepath.Join("Library", "LaunchAgents")},
		{name: "linux", goos: "linux", blockDir: filepath.Join(".config", "systemd", "user")},
	}

	for _, tc := range cases {
		t.Run(tc.name+" mkdir fail", func(t *testing.T) {
			withOS(t, tc.goos)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("XDG_CONFIG_HOME", "")
			record(t)

			blocker := filepath.Join(home, tc.blockDir)
			require.NoError(t, os.MkdirAll(filepath.Dir(blocker), 0o755))
			require.NoError(t, os.WriteFile(blocker, nil, 0o644))
			assert.Error(t, Install("/b/blitzd"))

			trayPath, err := TrayPath()
			require.NoError(t, err)
			trayDir := filepath.Dir(trayPath)
			require.NoError(t, os.MkdirAll(filepath.Dir(trayDir), 0o755))
			_ = os.WriteFile(trayDir, nil, 0o644)
			assert.Error(t, InstallTray("/b/blitz-tray"))
		})

		t.Run(tc.name+" write and remove fail", func(t *testing.T) {
			withOS(t, tc.goos)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("XDG_CONFIG_HOME", "")
			record(t)

			p, err := Path()
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Join(p, "child"), 0o755))
			assert.Error(t, Install("/b/blitzd"))
			assert.Error(t, Uninstall())

			tp, err := TrayPath()
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Join(tp, "child"), 0o755))
			assert.Error(t, InstallTray("/b/blitz-tray"))
			assert.Error(t, UninstallTray())
		})
	}
}

func TestInstallDarwinLogDirError(t *testing.T) {
	withOS(t, "darwin")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	record(t)

	// Block creation of ~/.blitz/logs by placing a file at ~/.blitz.
	require.NoError(t, os.WriteFile(filepath.Join(home, ".blitz"), nil, 0o644))
	assert.Error(t, Install("/b/blitzd"))
}

func TestFindServiceWindowsSuffix(t *testing.T) {
	withOS(t, "windows")
	dir := t.TempDir()
	exe := filepath.Join(dir, "blitzd.exe")
	require.NoError(t, os.WriteFile(exe, []byte("bin"), 0o755))
	want, err := filepath.EvalSymlinks(exe)
	require.NoError(t, err)

	got, err := FindService(dir)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestRunfilesRootsAndServiceDirs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("RUNFILES_DIR", dir)
	roots := RunfilesRoots()
	assert.NotEmpty(t, roots)
	assert.Equal(t, dir, roots[0])

	dirs := ServiceDirs()
	assert.NotEmpty(t, dirs)
	assert.Contains(t, dirs, filepath.Join(dir, "_main", "apps", "service"))
}

func TestRepairEdgeCases(t *testing.T) {
	t.Run("empty target returns false", func(t *testing.T) {
		fixed, err := RepairTray("")
		assert.NoError(t, err)
		assert.False(t, fixed)

		fixed, err = RepairService("")
		assert.NoError(t, err)
		assert.False(t, fixed)
	})

	t.Run("windows TrayProgram delegates to runProgram", func(t *testing.T) {
		withOS(t, "windows")
		assert.Empty(t, TrayProgram())
	})

	t.Run("service installed and present needs no repair", func(t *testing.T) {
		withOS(t, "linux")
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		record(t)
		bin := filepath.Join(t.TempDir(), "blitzd")
		require.NoError(t, os.WriteFile(bin, nil, 0o755))
		require.NoError(t, Install(bin))

		fixed, err := RepairService(bin)
		require.NoError(t, err)
		assert.False(t, fixed)
	})

	t.Run("repair propagates install error", func(t *testing.T) {
		withOS(t, "darwin")
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		record(t)

		gone := filepath.Join(t.TempDir(), "gone-bin")
		require.NoError(t, InstallTray(gone))
		require.NoError(t, Install(gone))

		old := RunSystem
		RunSystem = func(string, ...string) error { return errors.New("launchctl boom") }
		t.Cleanup(func() { RunSystem = old })

		fixed, err := RepairTray("/new/blitz-tray")
		assert.Error(t, err)
		assert.True(t, fixed)

		fixed, err = RepairService("/new/blitzd")
		assert.Error(t, err)
		assert.True(t, fixed)
	})
}
