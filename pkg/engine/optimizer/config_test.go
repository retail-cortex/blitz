// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package optimizer

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResolve(t *testing.T) {
	r := Settings{}.Resolve()
	assert.Equal(t, ModeGeneral, r.Mode, "general is the default profile")
	assert.Equal(t, DefaultMaxToolTokens, r.MaxToolTokens)
	assert.True(t, r.Filler(), "filler is stripped by default")
	assert.Equal(t, DefaultMaxToolTokens*4, r.MaxToolChars())

	off := false
	r = Settings{Enabled: true, Mode: " Coding ", MaxToolTokens: 100, StripFiller: &off}.Resolve()
	assert.Equal(t, ModeCoding, r.Mode, "modes are matched case-insensitively")
	assert.Equal(t, 400, r.MaxToolChars())
	assert.False(t, r.Filler())

	r = Settings{Mode: "telegraphic", MaxToolTokens: -5}.Resolve()
	assert.Equal(t, ModeGeneral, r.Mode, "an unknown mode falls back")
	assert.Equal(t, DefaultMaxToolTokens, r.MaxToolTokens, "a non-positive budget falls back")
	assert.Equal(t, DefaultMaxToolTokens*4, Settings{}.MaxToolChars(), "unresolved settings use the default budget")
	assert.True(t, Settings{}.Filler())
}

func TestValidMode(t *testing.T) {
	assert.True(t, ValidMode(ModeGeneral))
	assert.True(t, ValidMode(ModeCoding))
	assert.False(t, ValidMode(""))
	assert.False(t, ValidMode("Coding"), "ValidMode wants the canonical spelling")
}
