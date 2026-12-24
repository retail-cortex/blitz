// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/retail-cortex/blitz/pkg/config"
)

// Installed is a plugin in the store.
// Implements: PLG-52
type Installed struct {
	Name    string    `toml:"name"`
	Version string    `toml:"version"`
	Source  string    `toml:"source"` // where it came from, for update
	Hash    string    `toml:"hash"`
	Enabled bool      `toml:"enabled"`
	Time    time.Time `toml:"installed"`
	// ReviewWrites controls whether workspace writes from the plugin's
	// micro-CLI stage a diff for confirmation before applying (default true).
	ReviewWrites *bool `toml:"review_writes,omitempty"`
	// AllowAgentTools opts in to exposing this plugin's micro-CLI commands to
	// agents once the plugin is globally trusted (default false).
	AllowAgentTools bool `toml:"allow_agent_tools,omitempty"`
}

// ReviewWritesEnabled reports whether workspace writes require diff review
// before applying (true when ReviewWrites is unset).
// Implements: PLG-52
func (i Installed) ReviewWritesEnabled() bool {
	if i.ReviewWrites == nil {
		return true
	}
	return *i.ReviewWrites
}

// Store is where plugins are installed.
type Store struct {
	Dir string
}

// indexFile lists the installed plugins.
const indexFile = "installed.toml"

// Default is ~/.blitz/plugins.
func Default() *Store { return &Store{Dir: config.ExpandHome("~/.blitz/plugins")} }

// PluginDir is where an installed plugin's files are.
func (s *Store) PluginDir(i Installed) string { return filepath.Join(s.Dir, i.Name, i.Version) }

// ErrNotInstalled means no plugin of that name is installed.
var ErrNotInstalled = errors.New("no such plugin installed")

// List is the installed plugins, by name.
func (s *Store) List() ([]Installed, error) {
	var idx struct {
		Plugins []Installed `toml:"plugins"`
	}
	if _, err := toml.DecodeFile(filepath.Join(s.Dir, indexFile), &idx); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", indexFile, err)
	}
	slices.SortFunc(idx.Plugins, func(a, b Installed) int { return strings.Compare(a.Name, b.Name) })
	return idx.Plugins, nil
}

func (s *Store) save(list []Installed) error {
	return s.writeFile(indexFile, func(w io.Writer) error {
		fmt.Fprintln(w, "# Blitz's installed plugins; change them with blitz plugin.")
		return toml.NewEncoder(w).Encode(struct {
			Plugins []Installed `toml:"plugins"`
		}{list})
	})
}

// writeFile replaces name in the store with what write writes, through
// a synced temporary file, so a crash leaves the old file or the new.
func (s *Store) writeFile(name string, write func(io.Writer) error) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Dir, name+".*.tmp")
	if err != nil {
		return err
	}
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(s.Dir, name))
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// Get is the installed plugin name.
func (s *Store) Get(name string) (Installed, error) {
	list, err := s.List()
	if err != nil {
		return Installed{}, err
	}
	for _, i := range list {
		if i.Name == name {
			return i, nil
		}
	}
	return Installed{}, fmt.Errorf("%w: %s", ErrNotInstalled, name)
}

// Install copies the staged plugin into the store, enabled, replacing
// another version of it, and records its hash.
func (s *Store) Install(st *Staged) (Installed, error) {
	list, err := s.List()
	if err != nil {
		return Installed{}, err
	}
	i := Installed{Name: st.Name, Version: st.Version, Source: st.Source, Enabled: true, Time: time.Now().UTC().Truncate(time.Second)}
	dst := s.PluginDir(i)
	staging := dst + ".new"
	os.RemoveAll(staging)
	if err := copyTree(st.Dir, staging); err != nil {
		os.RemoveAll(staging)
		return Installed{}, err
	}
	if i.Hash, err = Hash(staging); err != nil {
		os.RemoveAll(staging)
		return Installed{}, err
	}
	if err := swapIn(staging, dst); err != nil {
		os.RemoveAll(staging)
		return Installed{}, err
	}
	for j, old := range list {
		if old.Name == i.Name {
			i.Enabled = old.Enabled
			if old.ReviewWrites != nil {
				v := *old.ReviewWrites
				i.ReviewWrites = &v
			}
			i.AllowAgentTools = old.AllowAgentTools
			if old.Version != i.Version {
				os.RemoveAll(s.PluginDir(old))
			}
			list = slices.Delete(list, j, j+1)
			break
		}
	}
	return i, s.save(append(list, i))
}

// swapIn renames staging to dst, moving any old dst aside first and
// putting it back if the rename fails, so dst is never half-deleted.
func swapIn(staging, dst string) error {
	old := dst + ".old"
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	had := true
	if err := os.Rename(dst, old); errors.Is(err, os.ErrNotExist) {
		had = false
	} else if err != nil {
		return err
	}
	if err := os.Rename(staging, dst); err != nil {
		if had {
			os.Rename(old, dst)
		}
		return err
	}
	if had {
		os.RemoveAll(old)
	}
	return nil
}

// SetEnabled turns an installed plugin on or off for every workspace.
func (s *Store) SetEnabled(name string, on bool) error {
	list, err := s.List()
	if err != nil {
		return err
	}
	for j := range list {
		if list[j].Name == name {
			list[j].Enabled = on
			return s.save(list)
		}
	}
	return fmt.Errorf("%w: %s", ErrNotInstalled, name)
}

// SetPreferences updates per-plugin global preferences in installed.toml.
// Nil arguments leave the corresponding preference unchanged.
// Implements: PLG-52
func (s *Store) SetPreferences(name string, reviewWrites *bool, allowAgentTools *bool) (Installed, error) {
	list, err := s.List()
	if err != nil {
		return Installed{}, err
	}
	for j := range list {
		if list[j].Name == name {
			if reviewWrites != nil {
				v := *reviewWrites
				list[j].ReviewWrites = &v
			}
			if allowAgentTools != nil {
				list[j].AllowAgentTools = *allowAgentTools
			}
			if err := s.save(list); err != nil {
				return Installed{}, err
			}
			return list[j], nil
		}
	}
	return Installed{}, fmt.Errorf("%w: %s", ErrNotInstalled, name)
}

// Remove deletes an installed plugin.
func (s *Store) Remove(name string) error {
	list, err := s.List()
	if err != nil {
		return err
	}
	for j, i := range list {
		if i.Name == name {
			if err := os.RemoveAll(filepath.Join(s.Dir, i.Name)); err != nil {
				return err
			}
			return s.save(slices.Delete(list, j, j+1))
		}
	}
	return fmt.Errorf("%w: %s", ErrNotInstalled, name)
}
