// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package images

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The catalog, and a model it doesn't know (spec_058_pictures PIC-01..03).
func TestLookup(t *testing.T) {
	m, ok := Lookup("gemini/gemini-3.1-flash-image")
	require.True(t, ok)
	assert.Equal(t, KindGemini, m.Kind)
	assert.Contains(t, m.Sizes, "0.5K")
	assert.Contains(t, m.Ratios, "8:1")
	assert.False(t, m.Assumed)
	assert.Equal(t, "gemini-nano-banana-3", Models()[0].ID, "the default first")

	nb3, ok := Lookup("gemini/gemini-nano-banana-3")
	require.True(t, ok)
	assert.Equal(t, "Gemini Nano Banana 3", nb3.Name)
	assert.Equal(t, []string{"1K", "2K", "4K", "8K"}, nb3.Sizes)
	assert.Equal(t, []string{"image/png", "image/jpeg"}, nb3.Formats)
	assert.Equal(t, 11340, nb3.OutputTokens("8K"))
	assert.Equal(t, 3780, nb3.OutputTokens("4K"))
	assert.InDelta(t, 0.014, nb3.SearchPerCall, 1e-9)

	im, ok := Lookup("imagen-5.0-generate")
	require.True(t, ok)
	assert.True(t, im.Assumed)
	assert.Equal(t, KindImagen, im.Kind)
	g, ok := Lookup("gemini-9-flash-image")
	require.True(t, ok)
	assert.True(t, g.Assumed)
	assert.Equal(t, 3, g.MaxReferences, "its family's most careful")
	_, ok = Lookup("gemini-4-argon")
	assert.False(t, ok)

	assert.Equal(t, 2520, m.OutputTokens("4K"))
	assert.Equal(t, 1120, m.OutputTokens("9K"), "1K's when the size isn't known")
	lite, _ := Lookup("gemini-3.1-flash-lite-image")
	assert.Equal(t, 1120, lite.OutputTokens(""))
	assert.Equal(t, 1120, lite.OutputTokens("4K"), "empty-key fallback when no 1K entry exists")
}

func TestModelPricingProviderAndOpenAILookup(t *testing.T) {
	cases := []struct {
		name         string
		id           string
		wantKind     string
		wantProvider string
		wantPerPic   bool
		wantAssumed  bool
	}{
		{name: "gemini nano banana 3", id: "gemini-nano-banana-3", wantKind: KindGemini, wantProvider: "gemini", wantPerPic: false, wantAssumed: false},
		{name: "gemini catalog", id: "gemini-nano-banana-2.1", wantKind: KindGemini, wantProvider: "gemini", wantPerPic: false, wantAssumed: false},
		{name: "imagen catalog", id: "imagen-3.0-generate-002", wantKind: KindImagen, wantProvider: "gemini", wantPerPic: true, wantAssumed: false},
		{name: "openai catalog", id: "openai/gpt-image-1", wantKind: KindOpenAI, wantProvider: "openai", wantPerPic: true, wantAssumed: true},
		{name: "openai unknown gpt-image", id: "gpt-image-99", wantKind: KindOpenAI, wantProvider: "openai", wantPerPic: true, wantAssumed: true},
		{name: "openai unknown dall-e", id: "dall-e-3", wantKind: KindOpenAI, wantProvider: "openai", wantPerPic: true, wantAssumed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, ok := Lookup(tc.id)
			require.True(t, ok)
			assert.Equal(t, tc.wantKind, m.Kind)
			assert.Equal(t, tc.wantProvider, m.ProviderOf())
			assert.Equal(t, tc.wantPerPic, m.PricedPerPicture())
			assert.Equal(t, tc.wantAssumed, m.Assumed)
		})
	}
}

func TestModelDeprecations(t *testing.T) {
	cases := []struct {
		id          string
		wantDate    string
		wantReplace string
	}{
		{id: "gemini-nano-banana-3", wantDate: "", wantReplace: ""},
		{id: "gemini-nano-banana-2.1", wantDate: "", wantReplace: ""},
		{id: "gpt-image-2.5-sunburst", wantDate: "", wantReplace: ""},
		{id: "gemini/gemini-2.5-flash-image", wantDate: "2027-03-15", wantReplace: "gemini-3.1-flash-lite-image"},
		{id: "gemini-3.1-flash-image", wantDate: "2027-05-28", wantReplace: "gemini-nano-banana-3"},
		{id: "gemini-3-pro-image", wantDate: "2027-05-28", wantReplace: "gemini-nano-banana-3"},
		{id: "gemini-3.1-flash-lite-image", wantDate: "2027-06-28", wantReplace: "gemini-nano-banana-3"},
		{id: "imagen-3.0-generate-002", wantDate: "2025-11-10", wantReplace: "gemini-nano-banana-3"},
		{id: "imagen-4.0-generate-001", wantDate: "2026-08-17", wantReplace: "gemini-nano-banana-3"},
		{id: "openai/gpt-image-1", wantDate: "2026-10-23", wantReplace: "gpt-image-2.5-sunburst"},
		{id: "openai/gpt-image-1.5", wantDate: "2026-12-01", wantReplace: "gpt-image-2.5-sunburst"},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			m, ok := Lookup(tc.id)
			require.True(t, ok)
			assert.Equal(t, tc.wantDate, m.DeprecationDate)
			assert.Equal(t, tc.wantReplace, m.ReplacementModel)
		})
	}

	byID := map[string]Model{}
	for _, m := range Models() {
		byID[m.ID] = m
	}
	assert.Equal(t, "2027-05-28", byID["gemini-3.1-flash-image"].DeprecationDate)
	assert.Equal(t, "gemini-nano-banana-3", byID["gemini-3.1-flash-image"].ReplacementModel)
	assert.Empty(t, byID["gemini-nano-banana-3"].DeprecationDate)
}

// What a model doesn't take, said with what it does (PIC-62).
func TestCheck(t *testing.T) {
	nb3, _ := Lookup("gemini-nano-banana-3")
	nano, _ := Lookup("gemini-nano-banana-2.1")
	imagen, _ := Lookup("imagen-3.0-generate-002")
	lite, _ := Lookup("gemini-3.1-flash-lite-image")
	assert.Empty(t, nb3.Check(Request{Prompt: "a city", AspectRatio: "21:9", Size: "8K", Thinking: "HIGH", Search: true, SearchImages: true, Format: "image/png",
		References: []Reference{{Role: RoleCharacter, MIME: "image/png"}, {Role: RoleStyle, MIME: "image/webp"}}}))
	assert.Contains(t, strings.Join(nb3.Check(Request{Prompt: "x", Size: "0.5K", Format: "image/webp"}), "; "), "doesn't make 0.5K")
	assert.Contains(t, strings.Join(nb3.Check(Request{Prompt: "x", Format: "image/webp"}), "; "), "doesn't make image/webp")
	assert.Empty(t, nano.Check(Request{Prompt: "a city", AspectRatio: "21:9", Size: "4K", Thinking: "HIGH", Search: true, SearchImages: true, Format: "image/webp", Quality: 90,
		References: []Reference{{Role: RoleCharacter, MIME: "image/png"}, {Role: RoleStyle, MIME: "image/webp"}}}))
	assert.Empty(t, imagen.Check(Request{Prompt: "a fox", Count: 4, AspectRatio: "16:9", Avoid: "blur", People: "ALLOW_ADULT", Seed: true, Enhance: true}))

	chars := make([]Reference, 5)
	for i := range chars {
		chars[i] = Reference{Role: RoleCharacter, MIME: "image/png"}
	}
	objects := make([]Reference, 11)
	for i := range objects {
		objects[i] = Reference{Role: RoleObject, MIME: "image/png"}
	}
	for _, tc := range []struct {
		name string
		m    Model
		r    Request
		want string
	}{
		{"no prompt", nano, Request{Prompt: " "}, "say what the picture shows"},
		{"imagen prompt too long", imagen, Request{Prompt: strings.Repeat("word ", 500)}, "longer than Imagen 3 takes"},
		{"imagen has no references", imagen, Request{Prompt: "x", References: []Reference{{MIME: "image/png"}}}, "doesn't start from pictures"},
		{"too many references", lite, Request{Prompt: "x", References: []Reference{{MIME: "image/png"}, {MIME: "image/png"}}}, "at most 1 reference"},
		{"a fifth character", nano, Request{Prompt: "x", References: chars}, "at most 4 character"},
		{"an eleventh object", nano, Request{Prompt: "x", References: objects[:11]}, "at most 10 object"},
		{"a role", nano, Request{Prompt: "x", References: []Reference{{Role: "hero", MIME: "image/png"}}}, "isn't a role"},
		{"a type", nano, Request{Prompt: "x", References: []Reference{{MIME: "image/gif"}}}, "PNG, JPEG or WebP"},
		{"too big", nano, Request{Prompt: "x", References: []Reference{{MIME: "image/png", Size: MaxReferenceBytes + 1}}}, "larger than 7 MB"},
		{"gemini makes one", nano, Request{Prompt: "x", Count: 2}, "at most 1 picture"},
		{"a ratio", imagen, Request{Prompt: "x", AspectRatio: "21:9"}, "doesn't make 21:9"},
		{"a size", nano, Request{Prompt: "x", Size: "0.5K"}, "doesn't make 0.5K"},
		{"one size", imagen, Request{Prompt: "x", Size: "2K"}, "has one size"},
		{"thinking", lite, Request{Prompt: "x", Thinking: "HIGH"}, "thinking level"},
		{"search", lite, Request{Prompt: "x", Search: true}, "doesn't search the web"},
		{"image search", imagen, Request{Prompt: "x", SearchImages: true}, "doesn't search images"},
		{"avoid", nano, Request{Prompt: "x", Avoid: "blur"}, "in the prompt itself"},
		{"people", nano, Request{Prompt: "x", People: "ALLOW_ALL"}, "people setting"},
		{"seed", nano, Request{Prompt: "x", Seed: true}, "doesn't take a seed"},
		{"enhance", nano, Request{Prompt: "x", Enhance: true}, "doesn't improve prompts"},
		{"format", lite, Request{Prompt: "x", Format: "image/webp"}, "doesn't make image/webp"},
		{"quality", nano, Request{Prompt: "x", Quality: 101}, "quality is 0 to 100"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Contains(t, strings.Join(tc.m.Check(tc.r), "; "), tc.want)
		})
	}
}
