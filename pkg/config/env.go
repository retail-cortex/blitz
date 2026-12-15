// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package config

import (
	"os"
	"strings"
)

func applyEnvOverrides(cfg *Config) {
	if p := os.Getenv("LLM_PROVIDER"); p != "" {
		cfg.LLM.Provider = strings.ToLower(p)
	}
	if key := os.Getenv("GEMINI_API_KEY"); key != "" && cfg.LLM.Gemini.APIKey == "" {
		cfg.LLM.Gemini.APIKey = key
	}
	if key := os.Getenv("GOOGLE_API_KEY"); key != "" && cfg.LLM.Gemini.APIKey == "" {
		cfg.LLM.Gemini.APIKey = key
	}
	if key := os.Getenv("OPENAI_API_KEY"); key != "" && cfg.LLM.OpenAI.APIKey == "" {
		cfg.LLM.OpenAI.APIKey = key
	}
	if b := os.Getenv("OPENAI_BASE_URL"); b != "" {
		cfg.LLM.OpenAI.BaseURL = b
	}
	if m := os.Getenv("OPENAI_MODEL"); m != "" {
		cfg.LLM.OpenAI.Model = m
	}
	if key := os.Getenv("ANTHROPIC_API_KEY"); key != "" && cfg.LLM.Anthropic.APIKey == "" {
		cfg.LLM.Anthropic.APIKey = key
	}
	if model := os.Getenv("BLITZ_MODEL"); model != "" {
		cfg.Blitz.DefaultModel = model
	}
	if agent := os.Getenv("BLITZ_AGENT"); agent != "" {
		cfg.Blitz.DefaultAgent = agent
	}
	if agency := os.Getenv("BLITZ_AGENCY"); agency != "" {
		cfg.Blitz.AgencyLevel = strings.ToLower(agency)
	}
	if level := os.Getenv("BLITZ_LOG_LEVEL"); level != "" {
		cfg.Log.Level = strings.ToLower(level)
	}
	// Loggers' levels, "gateway=debug,gateway.token=warn", over the
	// settings'.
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
	// The sandbox mode, over the settings (a container without one, say).
	if mode := os.Getenv("BLITZ_SANDBOX_SHELL"); mode != "" {
		cfg.Sandbox.Shell = mode
	}
	switch strings.ToLower(os.Getenv("BLITZ_TELEMETRY")) {
	case "1", "true", "yes", "on":
		cfg.Telemetry.Enabled = true
	case "0", "false", "no", "off":
		cfg.Telemetry.Enabled = false
	}
}
