// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/scratch"
	"github.com/retail-cortex/blitz/pkg/textutil"
)

// Scratches in a chat (.agents/specs/020-scratch-pad.md SCR-12, SCR-13):
// users explicitly attach workspace or global scratch files via
// @scratch:<filename>, @global-scratch:<filename>, or explicit ContextBlock
// attachments. Scratches are never implicitly indexed or mounted into the OS
// sandbox unless a workspace scratch block explicitly opts into read-only
// sandbox access.

// scratchMention matches @scratch:<filename> or @global-scratch:<filename>
// at the start of text or after whitespace (Implements: SCR-12).
var scratchMention = regexp.MustCompile(`(?:^|\s)@(global-scratch|scratch):(?:"([^"]+)"|(\S+))`)

// withScratches resolves explicit "scratch" / "global_scratch" ContextBlocks
// and @scratch:<filename> / @global-scratch:<filename> mentions in text via
// pkg/scratch.Manager, enforcing [scratches] max_attach_bytes (default 5 MiB)
// with a clear warning note when truncated (Implements: SCR-12).
func (w *Workspace) withScratches(_ context.Context, text string, blocks []api.ContextBlock) []api.ContextBlock {
	cfg := w.settings()
	maxBytes := scratchMaxAttachBytes(cfg)

	var mgr *scratch.Manager
	mgrOf := func() *scratch.Manager {
		if mgr == nil {
			mgr = scratch.NewManager(cfg.Dir, cfg.Scratches.GlobalDir)
		}
		return mgr
	}

	out := make([]api.ContextBlock, 0, len(blocks))
	seen := make(map[string]bool)
	for _, b := range blocks {
		if b.Kind != "scratch" && b.Kind != "global_scratch" {
			out = append(out, b)
			continue
		}
		resolved := w.resolveScratchBlock(mgrOf(), b, maxBytes)
		if resolved.URL != "" {
			seen[resolved.URL] = true
		}
		out = append(out, resolved)
	}

	for _, m := range scratchMention.FindAllStringSubmatch(text, -1) {
		prefix := m[1]
		name := m[2]
		if name == "" {
			name = strings.TrimRight(m[3], ".,;:!?)")
		}
		if name == "" {
			continue
		}
		scope, fallback := scratch.ScopeWorkspace, true
		if prefix == "global-scratch" {
			scope, fallback = scratch.ScopeGlobal, false
		}
		kind, refURL, title, body, _ := w.resolveScratch(mgrOf(), scope, fallback, name, maxBytes)
		if seen[refURL] {
			continue
		}
		seen[refURL] = true
		out = append(out, api.ContextBlock{
			Kind:  kind,
			URL:   refURL,
			Title: title,
			Text:  body,
		})
	}
	return out
}

// scratchSandboxReadOnlyDir returns the current workspace's canonical scratches
// directory when blocks contain an explicit workspace-scoped "scratch" block
// requesting read-only OS sandbox access, or "" otherwise (Implements: SCR-13).
// Global scratches and the internal scratch-workspace never receive a mount.
func (w *Workspace) scratchSandboxReadOnlyDir(blocks []api.ContextBlock) string {
	requested := false
	for _, b := range blocks {
		if b.Kind != "scratch" {
			continue
		}
		scope, _, _, sandboxRO := parseScratchBlockRef(b)
		if sandboxRO && scope == scratch.ScopeWorkspace {
			requested = true
			break
		}
	}
	if !requested {
		return ""
	}
	cfg := w.settings()
	if config.IsScratchWorkspace(cfg.Dir, w.Dir()) {
		return ""
	}
	dir := config.WorkspaceScratchDir(cfg.Dir, w.Dir())
	if dir == "" {
		return ""
	}
	globalDir := config.GlobalScratchDir(cfg.Dir, cfg.Scratches.GlobalDir)
	if globalDir != "" && filepath.Clean(dir) == filepath.Clean(globalDir) {
		return ""
	}
	return dir
}

func scratchMaxAttachBytes(cfg *config.Config) int64 {
	if cfg != nil && cfg.Scratches.MaxAttachBytes > 0 {
		return cfg.Scratches.MaxAttachBytes
	}
	return config.DefaultScratchMaxAttachBytes
}

func (w *Workspace) resolveScratchBlock(mgr *scratch.Manager, b api.ContextBlock, maxBytes int64) api.ContextBlock {
	scope, fallback, name, sandboxRO := parseScratchBlockRef(b)
	if b.Text != "" {
		title := strings.TrimSpace(b.Title)
		if title == "" {
			title = name
		}
		kind := "scratch"
		refURL := "scratch:workspace:" + name
		allowSandbox := sandboxRO
		if scope == scratch.ScopeGlobal {
			kind = "global_scratch"
			refURL = "scratch:global:" + name
			allowSandbox = false
		}
		if name == "" {
			refURL = strings.TrimSpace(b.URL)
		}
		return api.ContextBlock{
			Kind:            kind,
			URL:             refURL,
			Title:           title,
			Text:            formatScratchText(title, []byte(b.Text), maxBytes),
			SandboxReadOnly: allowSandbox,
		}
	}
	kind, refURL, title, body, isWorkspace := w.resolveScratch(mgr, scope, fallback, name, maxBytes)
	return api.ContextBlock{
		Kind:            kind,
		URL:             refURL,
		Title:           title,
		Text:            body,
		SandboxReadOnly: sandboxRO && isWorkspace,
	}
}

func parseScratchBlockRef(b api.ContextBlock) (scope scratch.Scope, fallback bool, name string, sandboxRO bool) {
	sandboxRO = b.SandboxReadOnly
	rawURL := strings.TrimSpace(b.URL)
	baseURL, rawQuery, hasQuery := strings.Cut(rawURL, "?")
	if hasQuery {
		if q, err := url.ParseQuery(rawQuery); err == nil {
			if strings.EqualFold(q.Get("sandbox_read_only"), "true") || strings.EqualFold(q.Get("sandbox"), "ro") {
				sandboxRO = true
			}
		}
	}

	if b.Kind == "global_scratch" {
		name = strings.TrimPrefix(baseURL, "scratch:global:")
		name = strings.TrimPrefix(name, "global-scratch:")
		name = strings.TrimPrefix(name, "scratch:")
		if name == "" {
			name = strings.TrimSpace(b.Title)
		}
		return scratch.ScopeGlobal, false, name, false
	}

	switch {
	case strings.HasPrefix(baseURL, "scratch:workspace:"):
		return scratch.ScopeWorkspace, false, strings.TrimPrefix(baseURL, "scratch:workspace:"), sandboxRO
	case strings.HasPrefix(baseURL, "scratch:global:"):
		return scratch.ScopeGlobal, false, strings.TrimPrefix(baseURL, "scratch:global:"), false
	case strings.HasPrefix(baseURL, "global-scratch:"):
		return scratch.ScopeGlobal, false, strings.TrimPrefix(baseURL, "global-scratch:"), false
	case strings.HasPrefix(baseURL, "scratch:"):
		return scratch.ScopeWorkspace, true, strings.TrimPrefix(baseURL, "scratch:"), sandboxRO
	case baseURL != "":
		return scratch.ScopeWorkspace, true, baseURL, sandboxRO
	default:
		return scratch.ScopeWorkspace, true, strings.TrimSpace(b.Title), sandboxRO
	}
}

func (w *Workspace) resolveScratch(mgr *scratch.Manager, scope scratch.Scope, fallback bool, name string, maxBytes int64) (kind, refURL, title, body string, isWorkspace bool) {
	if err := scratch.ValidateName(name); err != nil {
		if scope == scratch.ScopeGlobal {
			return "global_scratch", "scratch:global:" + name, name, fmt.Sprintf("global scratch file %q is invalid: %v", name, err), false
		}
		return "scratch", "scratch:" + name, name, fmt.Sprintf("scratch file %q is invalid: %v", name, err), false
	}

	if scope == scratch.ScopeGlobal {
		entry, data, err := mgr.Read(scratch.Ref{Scope: scratch.ScopeGlobal, Name: name})
		if err != nil {
			if errors.Is(err, scratch.ErrNotFound) {
				return "global_scratch", "scratch:global:" + name, name, fmt.Sprintf("global scratch file %q not found", name), false
			}
			return "global_scratch", "scratch:global:" + name, name, fmt.Sprintf("global scratch file %q couldn't be read: %v", name, err), false
		}
		return "global_scratch", "scratch:global:" + entry.Ref.Name, entry.Ref.Name, formatScratchText(entry.Ref.Name, data, maxBytes), false
	}

	entry, data, err := mgr.Read(scratch.Ref{Scope: scratch.ScopeWorkspace, WorkspaceID: w.Dir(), Name: name})
	if err == nil {
		return "scratch", "scratch:workspace:" + entry.Ref.Name, entry.Ref.Name, formatScratchText(entry.Ref.Name, data, maxBytes), true
	}

	if fallback && (errors.Is(err, scratch.ErrNotFound) || errors.Is(err, scratch.ErrInvalidWorkspace)) {
		gEntry, gData, gErr := mgr.Read(scratch.Ref{Scope: scratch.ScopeGlobal, Name: name})
		if gErr == nil {
			return "global_scratch", "scratch:global:" + gEntry.Ref.Name, gEntry.Ref.Name, formatScratchText(gEntry.Ref.Name, gData, maxBytes), false
		}
		if errors.Is(gErr, scratch.ErrNotFound) {
			return "scratch", "scratch:" + name, name, fmt.Sprintf("scratch file %q not found", name), false
		}
		return "scratch", "scratch:" + name, name, fmt.Sprintf("scratch file %q couldn't be read: %v", name, gErr), false
	}

	if errors.Is(err, scratch.ErrNotFound) {
		return "scratch", "scratch:workspace:" + name, name, fmt.Sprintf("workspace scratch file %q not found", name), false
	}
	return "scratch", "scratch:workspace:" + name, name, fmt.Sprintf("workspace scratch file %q couldn't be read: %v", name, err), false
}

func formatScratchText(name string, data []byte, maxBytes int64) string {
	if maxBytes <= 0 {
		maxBytes = config.DefaultScratchMaxAttachBytes
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return fmt.Sprintf("(binary scratch file %q, %d bytes: not shown)", name, len(data))
	}
	if len(data) == 0 {
		return fmt.Sprintf("(scratch file %q is empty)", name)
	}
	if int64(len(data)) > maxBytes {
		truncated := textutil.TruncateUTF8(string(data), int(maxBytes))
		return fmt.Sprintf("[warning: scratch file %q is %d bytes, exceeding the %d-byte attach limit; truncated to the first %d bytes]\n%s",
			name, len(data), maxBytes, len(truncated), truncated)
	}
	return string(data)
}
