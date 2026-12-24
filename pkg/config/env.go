// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"os"
	"strings"
)

type envStringOverride struct {
	env       string
	target    func(*Config) *string
	lower     bool
	onlyEmpty bool
}

var envStringOverrides = []envStringOverride{
	{env: "LLM_PROVIDER", target: func(c *Config) *string { return &c.LLM.Provider }, lower: true},
	{env: "GEMINI_API_KEY", target: func(c *Config) *string { return &c.LLM.Gemini.APIKey }, onlyEmpty: true},
	{env: "GOOGLE_API_KEY", target: func(c *Config) *string { return &c.LLM.Gemini.APIKey }, onlyEmpty: true},
	{env: "OPENAI_API_KEY", target: func(c *Config) *string { return &c.LLM.OpenAI.APIKey }, onlyEmpty: true},
	{env: "OPENAI_BASE_URL", target: func(c *Config) *string { return &c.LLM.OpenAI.BaseURL }},
	{env: "OPENAI_MODEL", target: func(c *Config) *string { return &c.LLM.OpenAI.Model }},
	{env: "ANTHROPIC_API_KEY", target: func(c *Config) *string { return &c.LLM.Anthropic.APIKey }, onlyEmpty: true},
	{env: "BLITZ_MODEL", target: func(c *Config) *string { return &c.Blitz.DefaultModel }},
	{env: "BLITZ_AGENT", target: func(c *Config) *string { return &c.Blitz.DefaultAgent }},
	{env: "BLITZ_AGENCY", target: func(c *Config) *string { return &c.Blitz.AgencyLevel }, lower: true},
	{env: "BLITZ_LOG_LEVEL", target: func(c *Config) *string { return &c.Log.Level }, lower: true},
	// The sandbox mode, over the settings (a container without one, say).
	{env: "BLITZ_SANDBOX_SHELL", target: func(c *Config) *string { return &c.Sandbox.Shell }},
	{env: "BLITZ_SCRATCH_DIR", target: func(c *Config) *string { return &c.Scratches.GlobalDir }},
}

func applyEnvOverrides(cfg *Config) {
	for _, ov := range envStringOverrides {
		applyEnvString(cfg, ov)
	}
	applyLogLevelOverrides(cfg)
	applyTelemetryEnv(cfg)
}

func applyEnvString(cfg *Config, ov envStringOverride) {
	val := os.Getenv(ov.env)
	if val == "" {
		return
	}
	dst := ov.target(cfg)
	if ov.onlyEmpty && *dst != "" {
		return
	}
	if ov.lower {
		val = strings.ToLower(val)
	}
	*dst = val
}

// applyLogLevelOverrides applies logger levels like "gateway=debug,gateway.token=warn"
// over the settings'.
func applyLogLevelOverrides(cfg *Config) {
	for _, pair := range strings.Split(os.Getenv("BLITZ_LOG_LEVELS"), ",") {
		name, level, ok := strings.Cut(pair, "=")
		if name = strings.TrimSpace(name); !ok || name == "" {
			continue
		}
		if cfg.Log.Levels == nil {
			cfg.Log.Levels = map[string]string{}
		}
		cfg.Log.Levels[name] = strings.ToLower(strings.TrimSpace(level))
	}
}

func applyTelemetryEnv(cfg *Config) {
	switch strings.ToLower(os.Getenv("BLITZ_TELEMETRY")) {
	case "1", "true", "yes", "on":
		cfg.Telemetry.Enabled = true
	case "0", "false", "no", "off":
		cfg.Telemetry.Enabled = false
	}
}
