// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
)

// orgVersions is, for each of the organization's agents the person has,
// the folder of each skill version it was published with (spec_053
// EN-82), read from the organization's items.json again when it changes.
type orgVersions struct {
	mu      sync.Mutex
	stamp   time.Time
	byAgent map[string]map[string]string
}

// skillVersions are agent's own versions of its skills, by skill name, to
// their folders: only for the organization's agent of that name, as it's
// loaded (a person's own agent of the name runs the provider's skills).
func (w *Workspace) skillVersions(agent string) map[string]string {
	org := w.settings().Org
	if org.PolicyDir == "" || agent == "" {
		return nil
	}
	spec, ok := w.agents.Get(agent)
	if !ok || !strings.HasPrefix(spec.Path, org.PolicyDir+string(filepath.Separator)) {
		return nil
	}
	st, err := os.Stat(filepath.Join(org.PolicyDir, config.OrgItemsFile))
	if err != nil {
		return nil
	}
	v := &w.orgVersions
	v.mu.Lock()
	defer v.mu.Unlock()
	if !st.ModTime().Equal(v.stamp) || v.byAgent == nil {
		v.byAgent = map[string]map[string]string{}
		for _, a := range org.Assets() {
			if a.Kind != "agent" || !a.On || a.State == "dependency" {
				continue
			}
			m := map[string]string{}
			for _, d := range a.Deps {
				if d.Kind != "skill" || d.Resolved == "" {
					continue
				}
				if dir := org.VersionDir(d.Name, d.Resolved); dirExists(dir) {
					m[d.Name] = dir
				}
			}
			v.byAgent[a.Name] = m
		}
		v.stamp = st.ModTime()
	}
	return v.byAgent[agent]
}

func dirExists(dir string) bool {
	st, err := os.Stat(dir)
	return err == nil && st.IsDir()
}
