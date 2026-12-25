// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package treeeval

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/agents"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/engine/tools/skillaudit"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
)

// Options configures an isolated execution-tree validation harness.
type Options struct {
	// WorkspaceDir is the root directory; a caller typically passes t.TempDir().
	WorkspaceDir string
	// UCToolsDir isolates Helios universal_constructor forged tools.
	UCToolsDir string
	// SkillsDisabled turns off skill tools and skill prompt indexes for A/B baselines.
	SkillsDisabled bool
	// TiersEnabled leaves model tiering on instead of pinning every tree node to LLM.
	TiersEnabled bool
	// MaxTurns caps model calls per RunTurn (default 20).
	MaxTurns int
	// Answer answers ask_user_question calls (default: first offered option, else "yes").
	Answer api.UserPromptFunc
	// MutateConfig allows custom config tweaks prior to constructing the tool registry.
	MutateConfig func(*config.Config)
}

// Harness runs Blitz's full 6-agent + 17-skill execution tree inside an
// isolated directory and inspects both tool trajectories and produced files.
type Harness struct {
	Dir      string
	UCDir    string
	Config   *config.Config
	Agents   *agents.Registry
	Skills   *skills.Provider
	Tools    *tools.Registry
	Engine   *runtime.Engine
	maxTurns int
}

// New constructs an isolated Harness around llm. Call Close when finished.
func New(ctx context.Context, llm model.LLM, opts Options) (*Harness, error) {
	if llm == nil {
		return nil, fmt.Errorf("llm model is required")
	}
	if opts.WorkspaceDir == "" {
		return nil, fmt.Errorf("workspace directory is required")
	}
	ucDir := cmp.Or(opts.UCToolsDir, filepath.Join(opts.WorkspaceDir, ".uc_tools"))

	cfg := config.DefaultConfig()
	cfg.Blitz.PermissionMode = string(api.ModeDefault)
	cfg.Checkpoints.Enabled = false
	cfg.Tools.WorkspaceDir = opts.WorkspaceDir
	cfg.Tools.UCToolsDir = ucDir
	cfg.Skills.Enabled = !opts.SkillsDisabled
	cfg.Tiers.Enabled = opts.TiersEnabled
	cfg.LLM.MaxRetries = 1
	cfg.Images.Enabled = false
	cfg.Web.Enabled = false
	cfg.Browser.Enabled = false
	if opts.MutateConfig != nil {
		opts.MutateConfig(cfg)
	}

	agentReg, _ := agents.NewRegistry()
	skillProv, _ := skills.NewProvider()
	toolReg, err := tools.NewRegistry(cfg, agentReg, skillProv)
	if err != nil {
		return nil, fmt.Errorf("tool registry: %w", err)
	}

	toolReg.Hooks().SetApprover(func(context.Context, api.ApprovalRequest) (api.Decision, error) {
		return api.DecisionOnce, nil
	})
	prompter := opts.Answer
	if prompter == nil {
		prompter = defaultPrompter
	}
	toolReg.Hooks().SetUserPrompter(prompter)

	eng, err := runtime.NewEngine(ctx, cfg, agentReg, skillProv, toolReg, llm)
	if err != nil {
		toolReg.Close()
		return nil, fmt.Errorf("engine: %w", err)
	}

	return &Harness{
		Dir:      opts.WorkspaceDir,
		UCDir:    ucDir,
		Config:   cfg,
		Agents:   agentReg,
		Skills:   skillProv,
		Tools:    toolReg,
		Engine:   eng,
		maxTurns: cmp.Or(opts.MaxTurns, 30),
	}, nil
}

func defaultPrompter(_ context.Context, _ string, options []string) (string, error) {
	if len(options) > 0 {
		return options[0], nil
	}
	return "yes", nil
}

// Close releases background processes and open workspace handles.
func (h *Harness) Close() {
	if h != nil && h.Tools != nil {
		h.Tools.Close()
	}
}

// SeedFiles writes relative file paths and contents into the harness workspace.
func (h *Harness) SeedFiles(files map[string]string) error {
	for rel, content := range files {
		full := filepath.Join(h.Dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// ReadFile reads a workspace-relative file produced or modified during a turn.
func (h *Harness) ReadFile(rel string) (string, error) {
	b, err := os.ReadFile(filepath.Join(h.Dir, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// RunTurn executes prompt on sessionID, recording root and foreground sub-agent
// events into a Trace.
func (h *Harness) RunTurn(ctx context.Context, sessionID, prompt string) (Trace, error) {
	sessionID = cmp.Or(sessionID, "eval-session")
	col := newTraceCollector()
	subCtx := runtime.WithSubagentEvents(ctx, func(ev *session.Event) {
		col.record(ev, true)
	})
	err := h.Engine.Execute(subCtx, sessionID, prompt, func(ev *session.Event) error {
		col.record(ev, false)
		return nil
	}, runtime.WithMaxTurns(h.maxTurns))
	return col.snapshot(h.Engine.Usage(sessionID)), err
}

// AuditWorkspace runs one of Blitz's compiled skillaudit analyzers (e.g.
// "go.audit", "python.audit", "r.audit", "playwright.audit", "sql.audit")
// against the harness workspace and returns the structured Report.
func (h *Harness) AuditWorkspace(ctx context.Context, entryPoint string, args ...string) (skillaudit.Report, error) {
	stdout, _, err := skillaudit.Run(ctx, dirWorkspaceReader{root: h.Dir}, entryPoint, args)
	if err != nil {
		return skillaudit.Report{}, err
	}
	var rep skillaudit.Report
	_ = json.Unmarshal([]byte(stdout), &rep)
	return rep, nil
}

type dirWorkspaceReader struct {
	root string
}

func (d dirWorkspaceReader) Walk(sub string, fn func(relPath string, isDir bool) error) error {
	fsys := os.DirFS(d.root)
	start := cmp.Or(filepath.ToSlash(filepath.Clean(sub)), ".")
	return fs.WalkDir(fsys, start, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return fn(p, entry.IsDir())
	})
}

func (d dirWorkspaceReader) ReadFileLimit(relPath string, limit int64) ([]byte, error) {
	f, err := os.Open(filepath.Join(d.root, filepath.FromSlash(relPath)))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}
