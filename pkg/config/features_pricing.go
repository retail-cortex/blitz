// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"strings"
	"time"
)

// PriceFor finds model's price in pricing: exact, else the longest
// configured prefix ("gemini-3.8-flash-001" uses "gemini-3.8-flash").
func PriceFor(pricing map[string]ModelPrice, model string) (ModelPrice, bool) {
	if p, ok := pricing[model]; ok {
		return p, true
	}
	best, found := "", false
	for name := range pricing {
		if strings.HasPrefix(model, name) && len(name) > len(best) {
			best, found = name, true
		}
	}
	return pricing[best], found
}

// ModelPrice is the cost per million tokens, in USD.
type ModelPrice struct {
	// InputPerMTok is the price of a million input tokens.
	InputPerMTok float64 `toml:"input_per_mtok"`
	// OutputPerMTok is the price of a million output tokens.
	OutputPerMTok float64 `toml:"output_per_mtok"`
	// CachedInputPerMTok is the price of a million input tokens read from the
	// prompt cache.
	CachedInputPerMTok float64 `toml:"cached_input_per_mtok"`
	// CacheWritePerMTok prices tokens written to the prompt cache (Anthropic
	// bills these above the input rate); 0 means the input rate.
	CacheWritePerMTok float64 `toml:"cache_write_per_mtok"`
}

// SearchPrice is what a search provider bills for its queries.
type SearchPrice struct {
	// Per1KQueries is the price of a thousand queries.
	Per1KQueries float64 `toml:"per_1k_queries"`
}

// DefaultSearchPricing are the providers' published prices past their
// free tiers: Google's grounding bills each search query Gemini runs.
var DefaultSearchPricing = map[string]SearchPrice{
	"google": {Per1KQueries: 14},
}

// SearchPriceFor is provider's price per query: the settings', else the
// default, else 0 (not billed per query, or unknown).
func (c *Config) SearchPriceFor(provider string) float64 {
	if p, ok := c.SearchPricing[provider]; ok {
		return p.Per1KQueries / 1000
	}
	return DefaultSearchPricing[provider].Per1KQueries / 1000
}

// DefaultPricing holds estimated list prices for the default models, as of
// the start of PriceChanges. They change over time; override them under
// [pricing."model-name"]. Use DefaultPricingAt for the prices in effect.
var DefaultPricing = map[string]ModelPrice{
	// Gemini 3.8 Flash at its introductory price, valid through 2026-12-31
	// (PriceChanges has the price from 2027-01-01).
	"gemini-3.8-flash": {InputPerMTok: 0.75, OutputPerMTok: 3.75, CachedInputPerMTok: 0.075},
	// Gemini 4 Argon, the default model since 2026-10-13, at its price
	// through 2026-11-30 (PriceChanges has the price from 2026-12-01).
	"gemini-4-argon": {InputPerMTok: 2.00, OutputPerMTok: 10.00, CachedInputPerMTok: 0.10},
	// The rest of Gemini 4 (the owner's figures, 2026-11-26), output
	// including thinking tokens: Carbon, for deep reasoning, at Argon's
	// prices and with its change on 2026-12-01 (PriceChanges); Neon, for
	// capability at speed; Hydrogen, for speed and everyday work.
	"gemini-4-carbon":   {InputPerMTok: 2.00, OutputPerMTok: 10.00, CachedInputPerMTok: 0.10},
	"gemini-4-neon":     {InputPerMTok: 3.00, OutputPerMTok: 15.00, CachedInputPerMTok: 0.15},
	"gemini-4-hydrogen": {InputPerMTok: 1.50, OutputPerMTok: 7.50, CachedInputPerMTok: 0.075},
	// Gemini Helium GA pricing (flat across 1M context window; output includes
	// thinking tokens); cache-write billing takes effect 2027-01-12 (PriceChanges).
	"gemini-helium":  {InputPerMTok: 1.50, OutputPerMTok: 7.50, CachedInputPerMTok: 0.075},
	"gemini-2.5-pro": {InputPerMTok: 1.25, OutputPerMTok: 10.00, CachedInputPerMTok: 0.31},
	"gpt-4o":         {InputPerMTok: 2.50, OutputPerMTok: 10.00, CachedInputPerMTok: 1.25},
	// Claude list prices; cache reads bill at 10% of input, 5-minute cache
	// writes at 125%.
	"claude-opus-5":    {InputPerMTok: 5.00, OutputPerMTok: 25.00, CachedInputPerMTok: 0.50, CacheWritePerMTok: 6.25},
	"claude-sonnet-5":  {InputPerMTok: 2.00, OutputPerMTok: 10.00, CachedInputPerMTok: 0.20, CacheWritePerMTok: 2.50},
	"claude-haiku-4-5": {InputPerMTok: 1.00, OutputPerMTok: 5.00, CachedInputPerMTok: 0.10, CacheWritePerMTok: 1.25},
	// Gemini's speech models ([audio] model): text in, audio tokens out.
	"gemini-2.5-flash-preview-tts": {InputPerMTok: 0.50, OutputPerMTok: 10.00},
	"gemini-2.5-pro-preview-tts":   {InputPerMTok: 1.00, OutputPerMTok: 20.00},
	// Gemini's image models ([images] model): a picture is output tokens
	// (about 1,100 for a 1K picture on 3.1 Flash Image).
	"gemini-3.1-flash-image":      {InputPerMTok: 0.50, OutputPerMTok: 60.00},
	"gemini-3.1-flash-lite-image": {InputPerMTok: 0.25, OutputPerMTok: 30.00},
	"gemini-3-pro-image":          {InputPerMTok: 2.00, OutputPerMTok: 120.00},
	// Nano Banana 3 (GA 2026-12-08) & Nano Banana 2.1: $30/1M image tokens
	// (3: 1K $0.034, 2K $0.050, 4K $0.113, 8K $0.340; 2.1: 1K $0.0336,
	// 2K $0.0504, 4K $0.113); text & thinking ($7.50) counted at image rate.
	"gemini-nano-banana-3":   {InputPerMTok: 1.50, OutputPerMTok: 30.00, CachedInputPerMTok: 0.15},
	"gemini-nano-banana-2.1": {InputPerMTok: 1.50, OutputPerMTok: 30.00, CachedInputPerMTok: 0.15},
}

// PriceChange is a published list price that takes effect on a date.
type PriceChange struct {
	Model string
	From  time.Time // UTC
	Price ModelPrice
}

// PriceChanges are announced changes to DefaultPricing, so a build made
// before a change still prices correctly after it.
var PriceChanges = []PriceChange{
	// The introductory Gemini 3.8 Flash price ends on 2026-12-31.
	{Model: "gemini-3.8-flash", From: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		Price: ModelPrice{InputPerMTok: 1.50, OutputPerMTok: 7.50, CachedInputPerMTok: 0.15}},
	// Gemini 4 Argon's price doubles on 2026-12-01.
	{Model: "gemini-4-argon", From: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Price: ModelPrice{InputPerMTok: 4.00, OutputPerMTok: 20.00, CachedInputPerMTok: 0.20}},
	// So does Gemini 4 Carbon's, the same day.
	{Model: "gemini-4-carbon", From: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Price: ModelPrice{InputPerMTok: 4.00, OutputPerMTok: 20.00, CachedInputPerMTok: 0.20}},
	// Gemini Helium cache-write billing (1.25x input rate) begins on 2027-01-12.
	{Model: "gemini-helium", From: time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC),
		Price: ModelPrice{InputPerMTok: 1.50, OutputPerMTok: 7.50, CachedInputPerMTok: 0.075, CacheWritePerMTok: 1.875}},
}

// DefaultPricingAt returns DefaultPricing with every price change in
// effect at t applied (a fresh map the caller may change).
func DefaultPricingAt(t time.Time) map[string]ModelPrice {
	out := make(map[string]ModelPrice, len(DefaultPricing))
	for k, v := range DefaultPricing {
		out[k] = v
	}
	var applied = map[string]time.Time{}
	for _, c := range PriceChanges {
		if !t.Before(c.From) && !c.From.Before(applied[c.Model]) {
			out[c.Model], applied[c.Model] = c.Price, c.From
		}
	}
	return out
}
