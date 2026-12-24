// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"strings"
	"time"
)

// Deprecation severity levels returned by DeprecationSeverity.
const (
	// DeprecationWarn marks a model with an upcoming deprecation more than 30 days away.
	DeprecationWarn = "warn"
	// DeprecationDanger marks a model that is retired or deprecated within 30 days.
	DeprecationDanger = "danger"
)

// ModelDeprecation records a model's announced deprecation or shutdown date
// (ISO YYYY-MM-DD in UTC) and optional recommended replacement model ID.
type ModelDeprecation struct {
	Date        string
	Replacement string
}

// DefaultDeprecations holds announced provider deprecation and shutdown dates
// verified against official Dec 2026 provider schedules.
var DefaultDeprecations = map[string]ModelDeprecation{
	// Google Gemini & Imagen
	"gemini-2.0-flash":               {Date: "2026-06-01", Replacement: "gemini-3-flash-preview"},
	"gemini-2.0-flash-lite":          {Date: "2026-06-01", Replacement: "gemini-3.1-flash-lite"},
	"gemini-2.5-pro":                 {Date: "2026-12-01", Replacement: "gemini-3.1-pro-preview"},
	"gemini-2.5-flash":               {Date: "2026-12-01", Replacement: "gemini-3-flash-preview"},
	"gemini-2.5-flash-image":         {Date: "2027-03-15", Replacement: "gemini-3.1-flash-lite-image"},
	"gemini-3-pro-preview":           {Date: "2026-03-09", Replacement: "gemini-3.1-pro-preview"},
	"gemini-3.1-flash-lite":          {Date: "2027-05-07", Replacement: "gemini-helium"},
	"gemini-3.1-flash-image-preview": {Date: "2026-06-25", Replacement: "gemini-nano-banana-3"},
	"gemini-3-pro-image-preview":     {Date: "2026-06-25", Replacement: "gemini-3-pro-image"},
	"gemini-3.1-flash-image":         {Date: "2027-05-28", Replacement: "gemini-nano-banana-3"},
	"gemini-3-pro-image":             {Date: "2027-05-28", Replacement: "gemini-nano-banana-3"},
	"gemini-3.1-flash-lite-image":    {Date: "2027-06-28", Replacement: "gemini-nano-banana-3"},
	"gemini-4-argon":                 {Date: "2026-12-15", Replacement: "gemini-4-carbon"},
	"imagen-3.0-generate-002":        {Date: "2025-11-10", Replacement: "gemini-nano-banana-3"},
	"imagen-4.0-generate-001":        {Date: "2026-08-17", Replacement: "gemini-nano-banana-3"},

	// Anthropic Claude
	"claude-3-5-sonnet":        {Date: "2025-10-28", Replacement: "claude-sonnet-4-6"},
	"claude-3-5-haiku":         {Date: "2026-02-19", Replacement: "claude-haiku-4-5"},
	"claude-3-7-sonnet":        {Date: "2026-02-19", Replacement: "claude-sonnet-4-6"},
	"claude-sonnet-4-20250514": {Date: "2026-06-15", Replacement: "claude-sonnet-4-6"},
	"claude-sonnet-4-0":        {Date: "2026-06-15", Replacement: "claude-sonnet-4-6"},
	"claude-opus-4-20250514":   {Date: "2026-06-15", Replacement: "claude-opus-4-6"},
	"claude-opus-4-0":          {Date: "2026-06-15", Replacement: "claude-opus-4-6"},
	"claude-sonnet-4-5":        {Date: "2026-11-30", Replacement: "claude-sonnet-4-6"},
	"claude-opus-4-5":          {Date: "2027-01-22", Replacement: "claude-opus-4-6"},

	// OpenAI
	"gpt-4o":        {Date: "2027-01-14", Replacement: "gpt-6-luna"},
	"gpt-4o-mini":   {Date: "2027-01-14", Replacement: "gpt-6-luna"},
	"gpt-4.1":       {Date: "2027-01-14", Replacement: "gpt-6-luna"},
	"gpt-4.1-mini":  {Date: "2027-01-14", Replacement: "gpt-6-luna"},
	"gpt-4.1-nano":  {Date: "2026-10-23", Replacement: "gpt-5.6-luna"},
	"o1":            {Date: "2026-10-23", Replacement: "gpt-5.6-sol"},
	"o1-pro":        {Date: "2026-10-23", Replacement: "gpt-5.6-sol"},
	"o3":            {Date: "2026-12-11", Replacement: "gpt-6.2-sol"},
	"o3-pro":        {Date: "2026-12-11", Replacement: "gpt-6.2-sol"},
	"o3-mini":       {Date: "2026-10-23", Replacement: "gpt-5.6-sol"},
	"o4-mini":       {Date: "2026-10-23", Replacement: "gpt-5.6-terra"},
	"gpt-5":         {Date: "2026-12-11", Replacement: "gpt-6.2-sol"},
	"gpt-5-pro":     {Date: "2026-12-11", Replacement: "gpt-6.2-sol"},
	"gpt-5-mini":    {Date: "2026-12-11", Replacement: "gpt-6.1-terra"},
	"gpt-5-nano":    {Date: "2026-12-11", Replacement: "gpt-6-luna"},
	"gpt-5.4-nano":  {Date: "2027-04-01", Replacement: "gpt-6-luna"},
	"gpt-image-1":   {Date: "2026-10-23", Replacement: "gpt-image-2.5-sunburst"},
	"gpt-image-1.5": {Date: "2026-12-01", Replacement: "gpt-image-2.5-sunburst"},
}

// DeprecationFor returns the announced deprecation record for model, if any.
// Optional provider/ prefixes are stripped, matching is case-insensitive, and
// prefix matches require an explicit snapshot or alias suffix (-20, -00,
// -latest, or @) so sibling variants (e.g. gpt-5.4 vs gpt-5, or
// gemini-2.5-flash-lite vs gemini-2.5-flash) never collide.
func DeprecationFor(model string) (ModelDeprecation, bool) {
	name := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = strings.TrimSpace(name[i+1:])
	}
	if name == "" {
		return ModelDeprecation{}, false
	}
	if d, ok := DefaultDeprecations[name]; ok {
		return d, true
	}
	best := ""
	for k := range DefaultDeprecations {
		if len(k) > len(best) && strings.HasPrefix(name, k) && isDeprecationSuffix(name[len(k):]) {
			best = k
		}
	}
	if best != "" {
		return DefaultDeprecations[best], true
	}
	return ModelDeprecation{}, false
}

func isDeprecationSuffix(rest string) bool {
	return strings.HasPrefix(rest, "-20") ||
		strings.HasPrefix(rest, "-00") ||
		rest == "-latest" ||
		strings.HasPrefix(rest, "@")
}

// DeprecationSeverity classifies an ISO YYYY-MM-DD deprecation date relative to
// now (in UTC): "" when date is empty or invalid, "danger" when retired or
// within 30 days (inclusive), and "warn" when more than 30 days away.
func DeprecationSeverity(date string, now time.Time) string {
	d, err := time.Parse("2006-01-02", strings.TrimSpace(date))
	if err != nil {
		return ""
	}
	u := now.UTC()
	today := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	if !d.After(today.Add(30 * 24 * time.Hour)) {
		return DeprecationDanger
	}
	return DeprecationWarn
}

// IsRetired reports whether an ISO YYYY-MM-DD deprecation date is on or before
// now's UTC calendar date.
func IsRetired(date string, now time.Time) bool {
	d, err := time.Parse("2006-01-02", strings.TrimSpace(date))
	if err != nil {
		return false
	}
	u := now.UTC()
	today := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	return !d.After(today)
}
