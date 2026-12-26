// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	hexColorRegex = regexp.MustCompile(`(?i)#([0-9a-f]{6}|[0-9a-f]{3})\b`)
	fontRegex     = regexp.MustCompile(`(?i)(?:font[-_]family|font):\s*["']?([a-zA-Z0-9\s,-]+)["']?`)
)

type brandJSON struct {
	Name            string `json:"name" yaml:"name"`
	PrimaryColor    string `json:"primary_color" yaml:"primary_color"`
	Primary         string `json:"primary" yaml:"primary"`
	SecondaryColor  string `json:"secondary_color" yaml:"secondary_color"`
	Secondary       string `json:"secondary" yaml:"secondary"`
	AccentColor     string `json:"accent_color" yaml:"accent_color"`
	Accent          string `json:"accent" yaml:"accent"`
	BackgroundColor string `json:"background_color" yaml:"background_color"`
	Background      string `json:"background" yaml:"background"`
	TextColor       string `json:"text_color" yaml:"text_color"`
	Text            string `json:"text" yaml:"text"`
	FontHeading     string `json:"font_heading" yaml:"font_heading"`
	FontBody        string `json:"font_body" yaml:"font_body"`
	Logo            string `json:"logo" yaml:"logo"`
	DarkMode        bool   `json:"dark_mode" yaml:"dark_mode"`
}

// DetectBrand scans the given workspace directory for branding guidelines,
// palettes, and assets, returning a normalized BrandTheme and whether brand
// artifacts were discovered.
func DetectBrand(workspaceDir string) (BrandTheme, bool) {
	theme := DefaultBrandTheme()
	if workspaceDir == "" {
		return theme, false
	}

	// 1. Candidate paths to probe directly
	candidates := []string{
		"brand.json",
		"theme.json",
		"brand.yaml",
		"brand.yml",
		"references/brand.md",
		".agents/brand.md",
		"docs/content/brand.md",
		"brand.md",
	}

	for _, rel := range candidates {
		full := filepath.Join(workspaceDir, filepath.FromSlash(rel))
		if data, err := os.ReadFile(full); err == nil {
			if parseStructuredBrand(rel, data, &theme) {
				validateAndContrastAdjust(&theme)
				return theme, true
			}
		}
	}

	// 2. Scan skill directories for brand references
	skillsDir := filepath.Join(workspaceDir, ".agents", "skills")
	var foundPath string
	var foundData []byte

	_ = filepath.WalkDir(skillsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := strings.ToLower(d.Name())
		if strings.Contains(name, "brand") && (strings.HasSuffix(name, ".md") || strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".yaml")) {
			if data, rerr := os.ReadFile(path); rerr == nil {
				foundPath = path
				foundData = data
				return fs.SkipAll
			}
		}
		return nil
	})

	if foundPath != "" && parseStructuredBrand(foundPath, foundData, &theme) {
		validateAndContrastAdjust(&theme)
		return theme, true
	}

	return theme, false
}

func parseStructuredBrand(filename string, data []byte, theme *BrandTheme) bool {
	ext := strings.ToLower(filepath.Ext(filename))

	// JSON parsing
	if ext == ".json" {
		var bj brandJSON
		if err := json.Unmarshal(data, &bj); err == nil {
			applyBrandJSON(&bj, theme)
			return true
		}
	}

	// YAML parsing
	if ext == ".yaml" || ext == ".yml" {
		var bj brandJSON
		if err := yaml.Unmarshal(data, &bj); err == nil {
			applyBrandJSON(&bj, theme)
			return true
		}
	}

	// Markdown parsing (extract hex codes, fonts, logos)
	text := string(data)
	hexes := hexColorRegex.FindAllString(text, -1)
	if len(hexes) > 0 {
		theme.PrimaryColor = normalizeHex(hexes[0])
		if len(hexes) > 1 {
			theme.SecondaryColor = normalizeHex(hexes[1])
		}
		if len(hexes) > 2 {
			theme.AccentColor = normalizeHex(hexes[2])
		}
		theme.Name = "Workspace Brand"

		// Detect background / text intention
		lower := strings.ToLower(text)
		if strings.Contains(lower, "dark mode") || strings.Contains(lower, "dark background") {
			theme.DarkMode = true
			theme.BackgroundColor = "#0B0E15"
			theme.SurfaceColor = "#161A23"
			theme.BorderColor = "#2C3344"
			theme.CodeBGColor = "#222836"
			theme.TextColor = "#E3E3E3"
			theme.TextMutedColor = "#A8B0BA"
		}

		// Detect fonts
		if fontMatches := fontRegex.FindAllStringSubmatch(text, -1); len(fontMatches) > 0 {
			rawFont := strings.TrimSpace(fontMatches[0][1])
			fontName := strings.Trim(strings.Split(rawFont, ",")[0], `"' `)
			if fontName != "" {
				theme.FontHeading = fontName
				theme.FontBody = fontName
			}
		}
		return true
	}

	return false
}

func applyBrandJSON(bj *brandJSON, theme *BrandTheme) {
	if bj.Name != "" {
		theme.Name = bj.Name
	} else {
		theme.Name = "Workspace Brand"
	}
	if c := firstNonEmpty(bj.PrimaryColor, bj.Primary); c != "" {
		theme.PrimaryColor = normalizeHex(c)
	}
	if c := firstNonEmpty(bj.SecondaryColor, bj.Secondary); c != "" {
		theme.SecondaryColor = normalizeHex(c)
	}
	if c := firstNonEmpty(bj.AccentColor, bj.Accent); c != "" {
		theme.AccentColor = normalizeHex(c)
	}
	if c := firstNonEmpty(bj.BackgroundColor, bj.Background); c != "" {
		theme.BackgroundColor = normalizeHex(c)
	}
	if c := firstNonEmpty(bj.TextColor, bj.Text); c != "" {
		theme.TextColor = normalizeHex(c)
	}
	if bj.FontHeading != "" {
		theme.FontHeading = bj.FontHeading
	}
	if bj.FontBody != "" {
		theme.FontBody = bj.FontBody
	}
	if bj.Logo != "" {
		theme.LogoPath = bj.Logo
	}
	theme.DarkMode = bj.DarkMode
}

func normalizeHex(h string) string {
	h = strings.TrimSpace(h)
	if !strings.HasPrefix(h, "#") {
		h = "#" + h
	}
	if len(h) == 4 { // #RGB -> #RRGGBB
		return fmt.Sprintf("#%c%c%c%c%c%c", h[1], h[1], h[2], h[2], h[3], h[3])
	}
	return strings.ToUpper(h)
}

func firstNonEmpty(strs ...string) string {
	for _, s := range strs {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// validateAndContrastAdjust ensures text color satisfies WCAG contrast against background
func validateAndContrastAdjust(theme *BrandTheme) {
	bgLum := relativeLuminance(theme.BackgroundColor)
	textLum := relativeLuminance(theme.TextColor)

	contrast := contrastRatio(bgLum, textLum)
	if contrast < 4.0 { // insufficient contrast: adjust text color
		if bgLum > 0.5 {
			theme.TextColor = "#0F172A"
			theme.TextMutedColor = "#475569"
			theme.DarkMode = false
		} else {
			theme.TextColor = "#F8FAFC"
			theme.TextMutedColor = "#94A3B8"
			theme.DarkMode = true
		}
	}
}

func relativeLuminance(hex string) float64 {
	hex = strings.TrimPrefix(hex, "#")
	if len(hex) < 6 {
		return 0.5
	}
	r, _ := strconv.ParseInt(hex[0:2], 16, 64)
	g, _ := strconv.ParseInt(hex[2:4], 16, 64)
	b, _ := strconv.ParseInt(hex[4:6], 16, 64)

	rs := float64(r) / 255.0
	gs := float64(g) / 255.0
	bs := float64(b) / 255.0

	return 0.2126*rs + 0.7152*gs + 0.0722*bs
}

func contrastRatio(l1, l2 float64) float64 {
	lighter := max(l1, l2)
	darker := min(l1, l2)
	return (lighter + 0.05) / (darker + 0.05)
}
