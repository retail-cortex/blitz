// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package urn is Blitz's resource names (spec_055_urns): one URN for each
// thing an organization's service keeps, made only of IDs, such as
// urn:blitz:runs:<run-id> or
// urn:blitz:artifacts:<workspace-id>:<job-id>:<run-id>/report.csv.
package urn

import (
	"crypto/sha1" //nolint:gosec // RFC 4122 UUIDv5 requires SHA-1; not used for cryptographic security.
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Kind is what a name names (RN-10, RN-12, RN-14).
type Kind string

// The kinds.
const (
	Users      Kind = "users"
	Groups     Kind = "groups"
	Workspaces Kind = "workspaces"
	Jobs       Kind = "jobs"
	Runs       Kind = "runs"
	Content    Kind = "content"
	Artifacts  Kind = "artifacts"
	Plugins    Kind = "plugins" // PIDX-01: urn:blitz:plugins:<plugin>[:<partition>][/<path>]
)

// ids is how many IDs each kind's names take.
var ids = map[Kind]int{
	Users:      1,
	Groups:     1,
	Workspaces: 1,
	Jobs:       1,
	Runs:       1,
	Content:    1,
	Artifacts:  3,
	Plugins:    2,
}

// localWorkspaceNS is the fixed RFC 4122 namespace UUID for deriving
// deterministic local workspace UUIDv5 identifiers (PIDX-02).
var localWorkspaceNS = [16]byte{
	0x6b, 0xa7, 0xb8, 0x10, 0x9d, 0xad, 0x11, 0xd1,
	0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8,
}

// prefix starts every name.
const prefix = "urn:blitz:"

// ErrName is Parse's error for a string that isn't a resource name.
var ErrName = errors.New("not a Blitz resource name")

// uuid is an ID's form: a UUID, lower case.
var uuid = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// pluginSeg validates a plugin name or partition segment (PIDX-01).
var pluginSeg = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Name is a resource name: a kind, its IDs (none for a collection, RN-03),
// and for artifacts a file's path under them.
type Name struct {
	Kind Kind
	IDs  []string
	// Path is a file's, "/"-separated and not encoded ("" for none).
	Path string
}

// New is the name of one thing of kind k with these IDs.
func New(k Kind, id ...string) (Name, error) {
	n := Name{Kind: k, IDs: id}
	return n, n.check()
}

// File is the name of a file under n, an artifacts name (RN-12).
func (n Name) File(path string) (Name, error) {
	f := Name{Kind: n.Kind, IDs: n.IDs, Path: path}
	return f, f.check()
}

// IsCollection says whether n names every thing of its kind.
func (n Name) IsCollection() bool { return len(n.IDs) == 0 }

// Parent is the name n is under: a file's thing, or for a thing with
// several IDs, the same kind with its last one dropped; ok is false for a
// collection or a thing with one ID.
func (n Name) Parent() (Name, bool) {
	switch {
	case n.Path != "":
		return Name{Kind: n.Kind, IDs: n.IDs}, true
	case len(n.IDs) > 1:
		return Name{Kind: n.Kind, IDs: n.IDs[:len(n.IDs)-1]}, true
	}
	return Name{}, false
}

func checkPath(p string) error {
	if p == "" {
		return nil
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: the path %q", ErrName, p)
		}
	}
	return nil
}

// LocalWorkspaceID derives a deterministic RFC 4122 UUIDv5 string from a
// canonical local workspace directory path (PIDX-02).
func LocalWorkspaceID(canonicalDir string) string {
	h := sha1.New() //nolint:gosec // RFC 4122 UUIDv5 requires SHA-1.
	h.Write(localWorkspaceNS[:])
	h.Write([]byte("blitz:local-workspace:" + canonicalDir))
	sum := h.Sum(nil)
	sum[6] = (sum[6] & 0x0f) | 0x50 // version 5
	sum[8] = (sum[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// ForWorkspace returns the canonical URN for a local workspace directory (PIDX-02).
func ForWorkspace(canonicalDir string) Name {
	return Name{Kind: Workspaces, IDs: []string{LocalWorkspaceID(canonicalDir)}}
}

// ForPlugin constructs a validated plugin URN (PIDX-01).
// partition and itemPath are optional.
func ForPlugin(pluginName, partition, itemPath string) (Name, error) {
	pluginName = strings.ToLower(pluginName)
	var idList []string
	if pluginName != "" {
		idList = append(idList, pluginName)
	}
	if partition != "" {
		idList = append(idList, strings.ToLower(partition))
	}
	n := Name{Kind: Plugins, IDs: idList, Path: itemPath}
	return n, n.check()
}

// Namespace returns the canonical namespace prefix of n without any item path
// (PIDX-03). For example, urn:blitz:plugins:gmail or urn:blitz:workspaces:<uuid>.
func (n Name) Namespace() string {
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteString(string(n.Kind))
	for _, id := range n.IDs {
		b.WriteByte(':')
		b.WriteString(id)
	}
	return b.String()
}

// HasPrefix reports whether n falls within or equals the given scope URN (PIDX-03).
func (n Name) HasPrefix(scope Name) bool {
	if n.Kind != scope.Kind {
		return false
	}
	if len(scope.IDs) > len(n.IDs) {
		return false
	}
	for i, id := range scope.IDs {
		if n.IDs[i] != id {
			return false
		}
	}
	if scope.Path == "" {
		return true
	}
	return n.Path == scope.Path || strings.HasPrefix(n.Path, scope.Path+"/")
}

func (n Name) check() error {
	want, ok := ids[n.Kind]
	switch {
	case !ok:
		return fmt.Errorf("%w: no kind %q", ErrName, n.Kind)
	case len(n.IDs) > want:
		return fmt.Errorf("%w: %s take %d IDs, not %d", ErrName, n.Kind, want, len(n.IDs))
	case n.Path != "" && n.Kind == Plugins && len(n.IDs) == 0:
		return fmt.Errorf("%w: plugins path requires a plugin name", ErrName)
	case n.Path != "" && n.Kind != Plugins && (n.Kind != Artifacts || len(n.IDs) != want):
		return fmt.Errorf("%w: only one run's artifacts or a plugin hold files", ErrName)
	}
	if n.Kind == Plugins {
		for _, id := range n.IDs {
			if !pluginSeg.MatchString(id) {
				return fmt.Errorf("%w: %q isn't a valid plugin segment", ErrName, id)
			}
		}
		return checkPath(n.Path)
	}
	for _, id := range n.IDs {
		if !uuid.MatchString(id) {
			return fmt.Errorf("%w: %q isn't an ID", ErrName, id)
		}
	}
	return checkPath(n.Path)
}

// String is n as a URN, its path encoded (RN-01, RN-02).
func (n Name) String() string {
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteString(string(n.Kind))
	for _, id := range n.IDs {
		b.WriteByte(':')
		b.WriteString(id)
	}
	if n.Path != "" {
		for _, seg := range strings.Split(n.Path, "/") {
			b.WriteByte('/')
			b.WriteString(url.PathEscape(seg))
		}
	}
	return b.String()
}

// Parse reads a resource name; urn and blitz may be in any case (RN-02),
// IDs too, and the result has them in lower case.
func Parse(s string) (Name, error) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return Name{}, fmt.Errorf("%w: %q", ErrName, s)
	}
	rest := s[len(prefix):]
	var n Name
	if head, path, ok := strings.Cut(rest, "/"); ok {
		rest = head
		var segs []string
		for _, seg := range strings.Split(path, "/") {
			dec, err := url.PathUnescape(seg)
			if err != nil {
				return Name{}, fmt.Errorf("%w: %q: %v", ErrName, s, err)
			}
			if strings.Contains(dec, "/") {
				return Name{}, fmt.Errorf("%w: %q: a path segment holds a /", ErrName, s)
			}
			segs = append(segs, dec)
		}
		n.Path = strings.Join(segs, "/")
		if n.Path == "" {
			return Name{}, fmt.Errorf("%w: the path %q", ErrName, path)
		}
	}
	parts := strings.Split(rest, ":")
	n.Kind = Kind(parts[0])
	for _, id := range parts[1:] {
		n.IDs = append(n.IDs, strings.ToLower(id))
	}
	if err := n.check(); err != nil {
		return Name{}, fmt.Errorf("%q: %w", s, err)
	}
	return n, nil
}

// MarshalText writes n as its URN.
func (n Name) MarshalText() ([]byte, error) { return []byte(n.String()), nil }

// UnmarshalText reads a URN into n.
func (n *Name) UnmarshalText(b []byte) error {
	p, err := Parse(string(b))
	if err != nil {
		return err
	}
	*n = p
	return nil
}
