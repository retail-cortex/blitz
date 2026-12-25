// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var (
	apiModelVendorRE = regexp.MustCompile(`^(?:anthropic|openai|google|vertex|vertex_ai|bedrock|azure)/`)
	apiModelRegionRE = regexp.MustCompile(`^(?:us|eu|apac|global|jp|au|us-gov|ca)\.`)
)

// normalizeAPIModelName strips leading gateway/vendor/region/publisher prefixes
// so APIOf routes vendor-qualified IDs to the right wire API.
func normalizeAPIModelName(model string) string {
	n := strings.ToLower(strings.TrimSpace(model))
	n = apiModelVendorRE.ReplaceAllString(n, "")
	n = strings.TrimPrefix(n, "models/")
	if i := strings.LastIndex(n, "/models/"); i >= 0 {
		n = n[i+len("/models/"):]
	}
	n = apiModelRegionRE.ReplaceAllString(n, "")
	n = strings.TrimPrefix(n, "anthropic.")
	return n
}

// APIOf is the API model speaks behind the gateway (MDL-112): APIs says,
// else its "*", else the name: Claude's Messages, Gemini's own API, and
// OpenAI's Responses for any other.
func (a APIConfig) APIOf(model string) string {
	if api := cmp.Or(a.APIs[model], a.APIs["*"]); api != "" {
		return api
	}
	name := normalizeAPIModelName(model)
	switch {
	case strings.HasPrefix(name, "claude"):
		return GatewayMessages
	case strings.HasPrefix(name, "gemini"):
		return GatewayGemini
	}
	return GatewayResponses
}

// PathOf is where api's requests go under base_url: Paths says, else
// DefaultGatewayPaths.
func (a APIConfig) PathOf(api string) string {
	return cmp.Or(a.Paths[api], DefaultGatewayPaths[api])
}

// ModelsURLPath is where the gateway lists its models: a path under
// base_url or a URL (MDL-115); "" when nothing does.
func (a APIConfig) ModelsURLPath() string {
	if a.ModelsPath == NoModelsList {
		return ""
	}
	return cmp.Or(a.ModelsPath, DefaultModelsPath)
}

// HasModelsMapping reports whether any custom JSON path is configured for
// parsing the model discovery response (MDL-116, ENG-07).
func (a APIConfig) HasModelsMapping() bool {
	return strings.TrimSpace(a.ModelsValuesPath) != "" ||
		strings.TrimSpace(a.ModelsIDPath) != "" ||
		strings.TrimSpace(a.ModelsDisplayNamePath) != ""
}

// ModelsList is the model list's settings (MDL-114, MDL-115): BaseURL
// the list's URL ({{TOKEN_SCRIPT}} kept, base_url's query on a path under
// it), and Headers models_headers, else on base_url's server the
// gateway's, else none, so no credential of the gateway's reaches
// another server. ok is false when nothing lists the models.
func (a APIConfig) ModelsList() (list APIConfig, ok bool) {
	where := a.ModelsURLPath()
	if where == "" || a.BaseURL == "" {
		return APIConfig{}, false
	}
	list = APIConfig{TokenScript: a.TokenScript, TokenScriptLanguage: a.TokenScriptLanguage, Headers: a.ModelsHeaders}
	if isURL(where) {
		list.BaseURL = where
		if len(list.Headers) == 0 && sameServer(where, a.BaseURL) {
			list.Headers = a.Headers
		}
		return list, true
	}
	base, query, hasQuery := strings.Cut(a.BaseURL, "?")
	list.BaseURL = strings.TrimSuffix(base, "/") + where
	if hasQuery {
		list.BaseURL += "?" + query
	}
	if len(list.Headers) == 0 {
		list.Headers = a.Headers
	}
	return list, true
}

// isURL reports whether models_path is a URL rather than a path.
func isURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// sameServer reports whether URLs a and b have one scheme, host and port.
func sameServer(a, b string) bool {
	ua, errA := url.Parse(strings.ReplaceAll(a, TokenPlaceholder, urlSentinel))
	ub, errB := url.Parse(strings.ReplaceAll(b, TokenPlaceholder, urlSentinel))
	return errA == nil && errB == nil && strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

// headerNameRE is an HTTP header name: a token (RFC 9110 §5.6.2).
var headerNameRE = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

// urlSentinel stands in for the placeholder while a URL is parsed: it is
// valid anywhere in one, so where it lands says where the placeholder was.
const urlSentinel = "blitztokenscriptplaceholder"

// Check reports why the settings can't build a model (spec_015_models
// MDL-100), or nil.
func (a APIConfig) Check() error {
	if err := checkAPIBaseURL(a.BaseURL); err != nil {
		return err
	}
	if len(a.Headers) == 0 {
		return errors.New("[llm.api] needs at least one header (headers)")
	}
	if err := checkHeaders("header", a.Headers); err != nil {
		return err
	}
	if err := checkHeaders("models_headers", a.ModelsHeaders); err != nil {
		return err
	}
	switch uses, script := a.UsesToken(), strings.TrimSpace(a.TokenScript) != ""; {
	case uses && !script:
		return fmt.Errorf("[llm.api] uses %s but has no token_script", TokenPlaceholder)
	case script && !uses:
		return fmt.Errorf("[llm.api] has a token_script but no header or base_url uses %s", TokenPlaceholder)
	}
	if !slices.Contains(TokenScriptLanguages, a.Language()) {
		return fmt.Errorf("[llm.api] token_script_language %q isn't one of %s", a.TokenScriptLanguage, strings.Join(TokenScriptLanguages, ", "))
	}
	return a.checkRoutes()
}

// checkHeaders reports what's wrong with headers' names and values; what
// names them in a message ("header", "models_headers").
func checkHeaders(what string, headers map[string]string) error {
	seen := map[string]string{}
	for _, name := range sortedKeys(headers) {
		if !headerNameRE.MatchString(name) {
			return fmt.Errorf("[llm.api] %s %q isn't a valid HTTP header name", what, name)
		}
		if other, dup := seen[strings.ToLower(name)]; dup {
			return fmt.Errorf("[llm.api] %s %q and %q are the same header", what, other, name)
		}
		seen[strings.ToLower(name)] = name
		if strings.ContainsAny(headers[name], "\r\n\x00") {
			return fmt.Errorf("[llm.api] %s %q's value has a line break", what, name)
		}
	}
	return nil
}

// pathPlaceholderRE is a {…} in a path.
var pathPlaceholderRE = regexp.MustCompile(`\{[^}]*\}`)

// checkRoutes reports what's wrong with apis, paths and models_path
// (MDL-114–114).
func (a APIConfig) checkRoutes() error {
	if err := a.checkAPIs(); err != nil {
		return err
	}
	if err := a.checkPaths(); err != nil {
		return err
	}
	if err := a.checkModelsPath(); err != nil {
		return err
	}
	return a.checkModelsMappings()
}

func (a APIConfig) checkAPIs() error {
	for _, model := range sortedKeys(a.APIs) {
		if !slices.Contains(GatewayAPIs, a.APIs[model]) {
			return fmt.Errorf("[llm.api] apis: %q's API %q isn't one of %s", model, a.APIs[model], strings.Join(GatewayAPIs, ", "))
		}
	}
	return nil
}

func (a APIConfig) checkPaths() error {
	for _, api := range sortedKeys(a.Paths) {
		path := a.Paths[api]
		if !slices.Contains(GatewayAPIs, api) {
			return fmt.Errorf("[llm.api] paths: %q isn't an API (%s)", api, strings.Join(GatewayAPIs, ", "))
		}
		if err := checkPath("paths."+api, path); err != nil {
			return err
		}
		if err := checkPathPlaceholders(api, path); err != nil {
			return err
		}
		// {model} and {method} are offered, never required: a gateway
		// may route Google's calls by a fixed path (MDL-113).
	}
	return nil
}

func checkPathPlaceholders(api, path string) error {
	google := api == GatewayGemini || api == GatewayVertex
	for _, ph := range pathPlaceholderRE.FindAllString(path, -1) {
		if ph != "{model}" && (ph != "{method}" || !google) {
			allowed := "{model}"
			if google {
				allowed = "{model}, {method}"
			}
			return fmt.Errorf("[llm.api] paths.%s: %s isn't something Blitz fills in (%s)", api, ph, allowed)
		}
	}
	return nil
}

func (a APIConfig) checkModelsPath() error {
	switch {
	case a.ModelsPath == "" || a.ModelsPath == NoModelsList:
		return nil
	case isURL(a.ModelsPath):
		return checkModelsURL(a.ModelsPath)
	case !strings.HasPrefix(a.ModelsPath, "/"):
		return fmt.Errorf("[llm.api] models_path %q must start with / (a path under base_url) or be an http or https URL", a.ModelsPath)
	default:
		return checkPath("models_path", a.ModelsPath)
	}
}

func (a APIConfig) checkModelsMappings() error {
	for _, p := range []struct {
		key, val string
	}{
		{"models_values_path", a.ModelsValuesPath},
		{"models_id_path", a.ModelsIDPath},
		{"models_display_name_path", a.ModelsDisplayNamePath},
	} {
		if err := CheckJSONPath(p.val); err != nil {
			return fmt.Errorf("[llm.api] %s: %w", p.key, err)
		}
	}
	return nil
}

// checkModelsURL reports why models_path's URL can't be asked for the
// model list (MDL-115): as base_url's, the token only in its path or
// query.
func checkModelsURL(raw string) error {
	u, err := url.Parse(strings.ReplaceAll(raw, TokenPlaceholder, urlSentinel))
	switch {
	case err != nil || u.Host == "" || strings.ContainsAny(raw, " \t\r\n"):
		return fmt.Errorf("[llm.api] models_path %q isn't a path starting with / or an absolute http or https URL", raw)
	case strings.Contains(u.Host, urlSentinel) || strings.Contains(u.User.String(), urlSentinel):
		return fmt.Errorf("[llm.api] models_path can use %s only in its path or query, not its host", TokenPlaceholder)
	case u.Fragment != "":
		return fmt.Errorf("[llm.api] models_path %q has a fragment (#…)", raw)
	}
	return nil
}

// checkPath reports why path can't go under base_url.
func checkPath(key, path string) error {
	switch {
	case !strings.HasPrefix(path, "/"):
		return fmt.Errorf("[llm.api] %s %q must start with /", key, path)
	case strings.ContainsAny(path, "?# \t\r\n"):
		return fmt.Errorf("[llm.api] %s %q is a path alone: no query, fragment or spaces", key, path)
	case strings.Contains(path, TokenPlaceholder):
		return fmt.Errorf("[llm.api] %s can't use %s: base_url and the headers can", key, TokenPlaceholder)
	}
	return nil
}

func checkAPIBaseURL(base string) error {
	if base == "" {
		return errors.New("[llm.api] needs a base_url")
	}
	u, err := url.Parse(strings.ReplaceAll(base, TokenPlaceholder, urlSentinel))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("[llm.api] base_url %q isn't an absolute http or https URL", base)
	}
	if strings.Contains(u.Host, urlSentinel) || strings.Contains(u.User.String(), urlSentinel) {
		return fmt.Errorf("[llm.api] base_url can use %s only in its path or query, not its host", TokenPlaceholder)
	}
	return nil
}
