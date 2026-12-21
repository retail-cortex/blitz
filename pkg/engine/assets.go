// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/catalog"
	"github.com/retail-cortex/blitz/pkg/packages"
)

// ValidateAssets checks the workspace's assets (.agents) as Blitz reads
// them (pkg/catalog, the engine's parsers), and what's worth fixing
// (spec_065 PK-14): for `blitz pkg validate`, which runs in the service.
func (w *Workspace) ValidateAssets(context.Context) ([]api.AssetFinding, error) {
	out := []api.AssetFinding{}
	for _, f := range packages.Validate(packages.Root(w.Dir()), CatalogCheck) {
		out = append(out, api.AssetFinding{Key: f.Key, Problems: f.Problems, Warnings: f.Warnings})
	}
	return out, nil
}

// CatalogCheck checks a file of an asset as Blitz reads it: every file but
// a skill's own (its scripts and references, read as it uses them).
func CatalogCheck(p string, data []byte) (bool, []string) {
	k, _, ok := catalog.Of(p)
	if !ok || k == catalog.SkillFile {
		return false, nil
	}
	_, probs := catalog.Check(p, data)
	return true, probs
}
