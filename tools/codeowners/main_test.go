// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Paths keep their first order, and a path owned twice lists both handles.
func TestGenerate(t *testing.T) {
	got, err := generate("# comment\n\nAda Lovelace @ada *\nAlan Turing  @alan  /pkg/engine/ *\n")
	require.NoError(t, err)
	assert.Equal(t, "# Generated from OWNERS.txt by //tools/codeowners. Don't edit: change\n# OWNERS.txt and run bazel run //tools/codeowners.\n\n"+
		"* @ada @alan\n/pkg/engine/ @alan\n", string(got))
}

func TestGenerateRefuses(t *testing.T) {
	for name, owners := range map[string]string{
		"no handle":      "Ada Lovelace *\n",
		"no name":        "@ada *\n",
		"no paths":       "Ada Lovelace @ada\n",
		"two handles":    "Ada Lovelace @ada @alan *\n",
		"no maintainers": "# nobody\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := generate(owners)
			assert.Error(t, err)
		})
	}
}
