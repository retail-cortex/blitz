// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetectBrandJSON(t *testing.T) {
	dir := t.TempDir()
	brandFile := filepath.Join(dir, "brand.json")
	content := `{
		"name": "Acme Corp",
		"primary_color": "#1E40AF",
		"secondary_color": "#3B82F6",
		"accent_color": "#F59E0B",
		"font_heading": "Inter",
		"font_body": "Inter",
		"dark_mode": false
	}`
	require.NoError(t, os.WriteFile(brandFile, []byte(content), 0o644))

	theme, ok := DetectBrand(dir)
	assert.True(t, ok)
	assert.Equal(t, "Acme Corp", theme.Name)
	assert.Equal(t, "#1E40AF", theme.PrimaryColor)
	assert.Equal(t, "#3B82F6", theme.SecondaryColor)
	assert.Equal(t, "#F59E0B", theme.AccentColor)
	assert.Equal(t, "Inter", theme.FontHeading)
	assert.False(t, theme.DarkMode)
}

func TestDetectBrandMarkdownInSkills(t *testing.T) {
	dir := t.TempDir()
	skillRefDir := filepath.Join(dir, ".agents", "skills", "design", "references")
	require.NoError(t, os.MkdirAll(skillRefDir, 0o755))

	refFile := filepath.Join(skillRefDir, "brand.md")
	content := `# Brand Guidelines

Our corporate primary is #0A2540, secondary #635BFF, and accent #00D4FF.
Typography: font-family: "Helvetica Neue", Arial, sans-serif.
Dark background mode supported.
`
	require.NoError(t, os.WriteFile(refFile, []byte(content), 0o644))

	theme, ok := DetectBrand(dir)
	assert.True(t, ok)
	assert.Equal(t, "#0A2540", theme.PrimaryColor)
	assert.Equal(t, "#635BFF", theme.SecondaryColor)
	assert.Equal(t, "#00D4FF", theme.AccentColor)
	assert.Equal(t, "Helvetica Neue", theme.FontHeading)
	assert.True(t, theme.DarkMode)
}

func TestDetectBrandFallbackToDefault(t *testing.T) {
	dir := t.TempDir()
	theme, ok := DetectBrand(dir)
	assert.False(t, ok)
	assert.Equal(t, DefaultBrandTheme().Name, theme.Name)
	assert.Equal(t, DefaultBrandTheme().PrimaryColor, theme.PrimaryColor)
}
