// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"cmp"
	"context"

	"github.com/retail-cortex/blitz/pkg/config"
)

// newClaudeACPModel creates a new model adapter communicating with Claude via Agent Client Protocol (ACP).
func newClaudeACPModel(_ context.Context, cfg config.ClaudeACPConfig, name string) (*antigravityModel, error) {
	name = cmp.Or(name, cfg.Model, "claude-sonnet-4-6")
	bin := cmp.Or(cfg.Path, "claude")
	args := cfg.Args
	if len(args) == 0 {
		args = []string{"--acp"}
	}
	agCfg := config.AntigravityConfig{
		Path:       bin,
		Transport:  cfg.Transport,
		SocketPath: cfg.SocketPath,
		Model:      name,
		Args:       args,
	}
	return &antigravityModel{
		name:          name,
		provider:      "claude-acp",
		skipIDEMCP:    true,
		cfg:           agCfg,
		sessions:      make(map[string]string),
		systemPrompts: make(map[string]string),
	}, nil
}
