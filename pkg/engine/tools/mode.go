// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
)

// StartingMode is the permission mode a workspace opens in: [blitz]
// permission_mode, else (unset) bypass for the older auto_approve = true,
// else auto.
func StartingMode(cfg *config.Config) (api.PermissionMode, error) {
	if strings.TrimSpace(cfg.Blitz.PermissionMode) == "" {
		if cfg.Blitz.AutoApprove {
			return api.ModeBypass, nil
		}
		return api.ModeAuto, nil
	}
	mode, err := api.ParsePermissionMode(cfg.Blitz.PermissionMode)
	if err != nil {
		return "", fmt.Errorf("blitz.permission_mode: %w", err)
	}
	return mode, nil // a mode set, default too, wins over auto_approve
}

// Mode returns the permission mode.
func (h *Hooks) Mode() api.PermissionMode {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.policy.Mode == "" {
		return api.ModeDefault
	}
	return h.policy.Mode
}

// ModeOf is the mode ctx's actions run in: an agent's own (WithMode),
// else the workspace's.
func (h *Hooks) ModeOf(ctx context.Context) api.PermissionMode {
	if m, ok := ctx.Value(modeKey{}).(api.PermissionMode); ok && m != "" {
		return m
	}
	return h.Mode()
}

// setMode changes the mode; Registry.SetPermissionMode checks bypass's
// requirement first.
func (h *Hooks) setMode(m api.PermissionMode) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.policy.Mode = m
}

// SetPermissionMode changes the permission mode, refusing bypass unless
// the OS sandbox is active.
func (r *Registry) SetPermissionMode(m api.PermissionMode) error {
	if _, err := api.ParsePermissionMode(string(m)); err != nil {
		return err
	}
	if m == api.ModeBypass && !r.ShellSandbox().Active() {
		return api.ErrBypassNeedsSandbox
	}
	if m == api.ModeUnsafe && r.orgActive {
		return api.ErrUnsafeNotHere
	}
	r.hooks.setMode(m)
	return nil
}
