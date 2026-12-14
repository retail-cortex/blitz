// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Dir returns the Blitz home directory (~/.blitz).
func Dir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".blitz"
	}
	return filepath.Join(home, ".blitz")
}

// ADCFile is the Application Default Credentials file Google's libraries
// read: GOOGLE_APPLICATION_CREDENTIALS, else gcloud's application-default
// login in its configuration directory ($CLOUDSDK_CONFIG, else
// ~/.config/gcloud, %APPDATA%\gcloud on Windows). It's "" when there's no
// such file, as on a Google Cloud machine, which has its own.
func ADCFile() string {
	if p := os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"); p != "" {
		return p
	}
	dir := os.Getenv("CLOUDSDK_CONFIG")
	if dir == "" && runtime.GOOS == "windows" {
		dir = filepath.Join(os.Getenv("APPDATA"), "gcloud")
	} else if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".config", "gcloud")
	}
	p := filepath.Join(dir, "application_default_credentials.json")
	if info, err := os.Stat(p); err != nil || info.IsDir() {
		return ""
	}
	return p
}

// ConfigDir returns the trusted directory to load .env.toml from, or "" if none.
func ConfigDir(prefixDir string) string {
	if prefixDir != "" {
		return ExpandHome(prefixDir)
	}
	if pfx := os.Getenv("MODENV_PREFIX"); pfx != "" {
		return ExpandHome(pfx)
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".blitz")
	}
	return ""
}

// ExpandHome expands a leading "~" or "~/" to the user's home directory.
// Other forms (e.g. "~user") are returned unchanged.
func ExpandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, "~"+string(filepath.Separator)) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[1:])
}

// IsWorkspaceRelative reports whether a configured search path points into the
// current workspace (a relative path) rather than a user-level location.
func IsWorkspaceRelative(p string) bool {
	return !filepath.IsAbs(ExpandHome(p))
}

// SkillSearchPaths returns skill directories to scan, expanded, with
// workspace-relative entries resolved against workspace (the working
// directory if ""). A project's skills load as prompt text; their scripts
// run only once the project is trusted (spec_031_project_config).
//
// The organization's skills (spec_053 EN-80) come first and last: the
// available ones the person switched on before theirs, so their own of a
// name wins; the required ones after, locked (the engine's Lock), so
// nothing replaces them.
func (c *Config) SkillSearchPaths(workspace string) []string {
	return c.Org.around("skills", resolvePaths(c.Skills.Paths, workspace))
}

// UserAgentsDir holds the user's own agents, for every workspace.
const UserAgentsDir = "~/.blitz/agents"

// ProjectAgentsDir holds a workspace's agents, relative to it.
const ProjectAgentsDir = ".agents/agents"

// ProjectScratchDir is a workspace's scratch folder for the agents'
// working files, relative to it; git ignores it (its own .gitignore).
const ProjectScratchDir = ".agents/scratch"

// ProjectScriptsDir holds a workspace's support scripts, relative to it.
const ProjectScriptsDir = ".agents/scripts"

// AgentSearchPaths returns directories to scan for user-defined agents,
// resolved like SkillSearchPaths: the user's, then the workspace's.
//
// The organization's agents come first and last, as its skills do.
func (c *Config) AgentSearchPaths(workspace string) []string {
	return c.Org.around("agents", resolvePaths([]string{UserAgentsDir, ProjectAgentsDir}, workspace))
}

func resolvePaths(paths []string, workspace string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if IsWorkspaceRelative(p) && workspace != "" {
			out = append(out, filepath.Join(workspace, p))
		} else {
			out = append(out, ExpandHome(p))
		}
	}
	return out
}
