// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package scratch manages persistent, typed scratch files scoped to either an
// active workspace (~/.blitz/workspaces/<id>/scratches/) or the user's global
// scratch directory (~/.blitz/scratches/) per .agents/specs/020-scratch-pad.md.
package scratch

import (
	"errors"
	"io/fs"
	"regexp"
	"time"
)

var atomicTempRe = regexp.MustCompile(`^\..+-[0-9]+$`)

// Scope identifies whether a scratch file belongs to a specific workspace or
// to the global scratch directory.
type Scope string

const (
	// ScopeWorkspace stores scratch files under the workspace's Blitz metadata
	// directory (~/.blitz/workspaces/<id>/scratches/). Implements: SCR-01.
	ScopeWorkspace Scope = "workspace"
	// ScopeGlobal stores scratch files under the global Blitz scratch
	// directory (~/.blitz/scratches/). Implements: SCR-02.
	ScopeGlobal Scope = "global"
)

// Ref uniquely identifies a scratch file by scope, workspace, and basename.
type Ref struct {
	Scope       Scope
	WorkspaceID string
	Name        string
}

// Entry describes a scratch file's metadata and resolved path on disk.
type Entry struct {
	Ref        Ref
	Extension  string
	LanguageID string
	SizeBytes  int64
	UpdatedAt  time.Time
	Path       string
}

// EventType classifies a filesystem change event emitted by Watch.
type EventType string

const (
	// EventCreated indicates a new scratch file appeared on disk.
	EventCreated EventType = "created"
	// EventUpdated indicates an existing scratch file was modified on disk.
	EventUpdated EventType = "updated"
	// EventDeleted indicates a scratch file was removed or renamed away.
	EventDeleted EventType = "deleted"
)

// WatchEvent reports a coalesced filesystem change for a single scratch file.
type WatchEvent struct {
	Type  EventType
	Entry Entry
}

// Sentinel errors returned by Manager operations.
var (
	// ErrInvalidScope is returned when a Scope is neither ScopeWorkspace nor ScopeGlobal.
	ErrInvalidScope = errors.New("invalid scratch scope")
	// ErrInvalidWorkspace is returned when a workspace path is missing, relative,
	// non-existent, not a directory, or points to the internal scratch-workspace.
	ErrInvalidWorkspace = errors.New("invalid workspace path")
	// ErrInvalidName is returned when a scratch filename is empty, not a plain
	// basename, contains traversal or separator characters, or refers to a symlink.
	ErrInvalidName = errors.New("invalid scratch name")
	// ErrInvalidExtension is returned when a file extension fails normalization.
	ErrInvalidExtension = errors.New("invalid scratch extension")
	// ErrNotFound is returned when the requested scratch file does not exist.
	ErrNotFound = errors.New("scratch file not found")
	// ErrAlreadyExists is returned when a rename or transfer target already exists.
	ErrAlreadyExists = errors.New("scratch file already exists")
	// ErrBufferNonEmpty is returned when rotating buffer_1.txt..buffer_5.txt would
	// overwrite a non-empty buffer_1.txt without overwrite enabled. Implements: SCR-10.
	ErrBufferNonEmpty = errors.New("scratch buffer is non-empty")
)

func normalizeWorkspaceID(scope Scope, workspaceID string) string {
	if scope == ScopeGlobal {
		return ""
	}
	return workspaceID
}

func entryFromInfo(ref Ref, path string, info fs.FileInfo) Entry {
	ext := extensionOf(ref.Name)
	return Entry{
		Ref:        Ref{Scope: ref.Scope, WorkspaceID: normalizeWorkspaceID(ref.Scope, ref.WorkspaceID), Name: ref.Name},
		Extension:  ext,
		LanguageID: LanguageForExtension(ext),
		SizeBytes:  info.Size(),
		UpdatedAt:  info.ModTime().UTC(),
		Path:       path,
	}
}

func deletedEntry(ref Ref, path string) Entry {
	ext := extensionOf(ref.Name)
	return Entry{
		Ref:        Ref{Scope: ref.Scope, WorkspaceID: normalizeWorkspaceID(ref.Scope, ref.WorkspaceID), Name: ref.Name},
		Extension:  ext,
		LanguageID: LanguageForExtension(ext),
		Path:       path,
	}
}

func isIgnoredName(name string) bool {
	return name == ".DS_Store" || atomicTempRe.MatchString(name)
}
