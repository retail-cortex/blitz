// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/retail-cortex/blitz/pkg/config"
)

type geminiMCPServer struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	Cwd     string            `json:"cwd"`
	URL     string            `json:"url"`
	HTTPURL string            `json:"httpUrl"`
	Headers map[string]string `json:"headers"`
	Timeout int               `json:"timeout"`
}

var geminiSpecialSyntax = regexp.MustCompile(`!\{|@\{`)

// ImportGemini converts the Gemini CLI extension in src
// (gemini-extension.json, commands/**/*.toml) into a Blitz plugin in out.
func ImportGemini(src, out string) (*Report, error) {
	var manifest struct {
		Name            string                     `json:"name"`
		Version         string                     `json:"version"`
		Description     string                     `json:"description"`
		ContextFileName any                        `json:"contextFileName"`
		ExcludeTools    []string                   `json:"excludeTools"`
		MCPServers      map[string]geminiMCPServer `json:"mcpServers"`
	}
	if err := readJSON(filepath.Join(src, "gemini-extension.json"), &manifest); err != nil {
		return nil, fmt.Errorf("not a Gemini CLI extension: %w", err)
	}
	r := &Report{Plugin: Meta{Name: slug(manifest.Name), Version: manifest.Version, Description: manifest.Description}, Out: out}
	if err := r.start(); err != nil {
		return nil, err
	}
	if err := r.importGeminiMCP(manifest.MCPServers); err != nil {
		return nil, err
	}
	r.importGeminiCommands(filepath.Join(src, "commands"))
	if manifest.ContextFileName != nil || exists(filepath.Join(src, "GEMINI.md")) {
		r.Skipped = append(r.Skipped, "context file: plugins don't add instructions (put it in the project's AGENTS.md or BLITZ.md)")
	}
	if len(manifest.ExcludeTools) > 0 {
		r.Skipped = append(r.Skipped, "excludeTools: use deny rules in your settings instead")
	}
	return r, r.finish()
}

func (r *Report) importGeminiMCP(mcpServers map[string]geminiMCPServer) error {
	var servers []config.MCPServerConfig
	for _, name := range sortedKeysOf(mcpServers) {
		s := mcpServers[name]
		url := s.HTTPURL
		if url == "" && s.URL != "" {
			r.Skipped = append(r.Skipped, "MCP server "+name+sseSkipReason)
			continue
		}
		if s.Cwd != "" {
			r.Skipped = append(r.Skipped, "MCP server "+name+": cwd (it runs in the workspace)")
		}
		servers = append(servers, config.MCPServerConfig{
			Name: name, Command: geminiVars(s.Command), Args: geminiVarsAll(s.Args), Env: s.Env, URL: url, Headers: s.Headers,
			TimeoutSeconds: s.Timeout / 1000,
		})
		r.Added = append(r.Added, "MCP server: "+name)
	}
	if len(servers) == 0 {
		return nil
	}
	return writeTOML(filepath.Join(r.Out, MCPFile), config.MCPConfig{Servers: servers})
}

// importGeminiCommands converts commands/a/b.toml (/a:b in Gemini) to a-b.md.
func (r *Report) importGeminiCommands(root string) {
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".toml") {
			return nil
		}
		r.importGeminiCommand(root, p)
		return nil
	})
}

func (r *Report) importGeminiCommand(root, p string) {
	var c struct {
		Description string `toml:"description"`
		Prompt      string `toml:"prompt"`
	}
	rel, _ := filepath.Rel(root, p)
	name := slug(strings.ReplaceAll(strings.TrimSuffix(filepath.ToSlash(rel), ".toml"), "/", "-"))
	if _, err := toml.DecodeFile(p, &c); err != nil || strings.TrimSpace(c.Prompt) == "" {
		r.Skipped = append(r.Skipped, "command "+rel+": no prompt")
		return
	}
	body := strings.ReplaceAll(c.Prompt, "{{args}}", "$ARGUMENTS")
	if geminiSpecialSyntax.MatchString(body) {
		r.Skipped = append(r.Skipped, "command "+rel+": !{…} and @{…} are kept as text (Blitz doesn't run them)")
	}
	md := "---\ndescription: " + yamlString(c.Description) + "\n---\n" + body + "\n"
	if err := write(filepath.Join(r.Out, CommandsDir, name+".md"), md); err != nil {
		r.Skipped = append(r.Skipped, "command "+rel+": "+err.Error())
		return
	}
	r.Added = append(r.Added, "command: /"+name)
}

func geminiVars(s string) string {
	return strings.ReplaceAll(s, "${extensionPath}", RootVar)
}

func geminiVarsAll(list []string) []string {
	var out []string
	for _, v := range list {
		out = append(out, geminiVars(v))
	}
	return out
}
