// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"maps"
	"reflect"
	"slices"
)

// EachSecret calls f with every credential the settings hold and puts
// back what it returns: the providers' API keys (Azure's included), the
// web search key, the api gateway's headers, http hooks' headers, MCP
// servers' environment and header values, and OAuth providers' client
// secrets (Implements: OAUTH-12). It's the one list of what's secret:
// `blitz config show` masks with it and the log redactor collects with
// it. Maps and slices are copied before they're written, so a shallow
// copy of a Config can be masked without changing the original.
func (c *Config) EachSecret(f func(string) string) {
	c.EachNamedSecret(func(_, v string) string { return f(v) })
}

// EachNamedSecret is EachSecret, with each value's name: "" for a single
// credential (an API key), else its environment variable's or header's
// name, for callers that treat a map's values by what they're called.
func (c *Config) EachNamedSecret(f func(name, value string) string) {
	for _, p := range c.credentials() {
		*p = f("", *p)
	}
	eachValue := func(m map[string]string) map[string]string {
		if len(m) == 0 {
			return m
		}
		out := maps.Clone(m)
		for k, v := range out {
			out[k] = f(k, v)
		}
		return out
	}
	c.LLM.API.Headers = eachValue(c.LLM.API.Headers)
	c.MCP.Servers = slices.Clone(c.MCP.Servers)
	for i := range c.MCP.Servers {
		c.MCP.Servers[i].Env = eachValue(c.MCP.Servers[i].Env)
		c.MCP.Servers[i].Headers = eachValue(c.MCP.Servers[i].Headers)
	}
	// Every event's hooks: HooksConfig's []HookConfig fields.
	hooks := reflect.ValueOf(&c.Hooks).Elem()
	for i := range hooks.NumField() {
		list, ok := hooks.Field(i).Interface().([]HookConfig)
		if !ok || len(list) == 0 {
			continue
		}
		list = slices.Clone(list)
		for j := range list {
			list[j].Headers = eachValue(list[j].Headers)
		}
		hooks.Field(i).Set(reflect.ValueOf(list))
	}
	// OAuth provider client secrets, visited in sorted key order for determinism
	// (Implements: OAUTH-12).
	if len(c.OAuth.Providers) > 0 {
		out := maps.Clone(c.OAuth.Providers)
		for _, id := range sortedKeysOf(out) {
			p := out[id]
			p.ClientSecret = f("", p.ClientSecret)
			out[id] = p
		}
		c.OAuth.Providers = out
	}
}

// SecretValues lists the credentials EachSecret visits, empty ones left out.
func (c *Config) SecretValues() []string {
	cp := *c
	var out []string
	cp.EachSecret(func(s string) string {
		if s != "" {
			out = append(out, s)
		}
		return s
	})
	return out
}

// credentials are the settings' single-valued secrets.
func (c *Config) credentials() []*string {
	return []*string{&c.LLM.Gemini.APIKey, &c.LLM.Anthropic.APIKey, &c.LLM.OpenAI.APIKey, &c.LLM.Azure.APIKey, &c.Web.SearchAPIKey}
}
