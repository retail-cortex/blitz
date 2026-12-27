// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package oauth

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	maxTokenResponseBytes = 1 << 20 // 1 MiB
	maxUserInfoBytes      = 64 << 10
)

type tokenResponse struct {
	AccessToken  string
	RefreshToken string
	TokenType    string
	ExpiresIn    int64
	Scopes       []string
	AccountHint  string
}

type oauthError struct {
	StatusCode  int
	Code        string
	Description string
}

func (e *oauthError) Error() string {
	switch {
	case e.Code != "" && e.Description != "":
		return fmt.Sprintf("oauth error %s (%s) [HTTP %d]", e.Code, e.Description, e.StatusCode)
	case e.Code != "":
		return fmt.Sprintf("oauth error %s [HTTP %d]", e.Code, e.StatusCode)
	default:
		return fmt.Sprintf("oauth token endpoint returned HTTP %d", e.StatusCode)
	}
}

// isRevoked reports whether the OAuth server indicated the refresh grant is
// permanently invalid or revoked and the user must re-authenticate
// (Implements: OAUTH-08).
func (e *oauthError) isRevoked() bool {
	if e.StatusCode == http.StatusUnauthorized {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(e.Code)) {
	case "invalid_grant", "invalid_refresh_token", "token_revoked", "invalid_auth":
		return true
	default:
		return false
	}
}

func postTokenForm(ctx context.Context, client *http.Client, spec ProviderSpec, form url.Values) (tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, spec.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, fmt.Errorf("building token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// Always request JSON; required for GitHub (AcceptJSON) and Slack v2 (Implements: OAUTH-01).
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return tokenResponse{}, fmt.Errorf("posting token request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponseBytes))
	if err != nil {
		return tokenResponse{}, fmt.Errorf("reading token response: %w", err)
	}
	return parseTokenResponse(spec, resp.StatusCode, resp.Header.Get("Content-Type"), body)
}

func parseTokenResponse(spec ProviderSpec, status int, contentType string, body []byte) (tokenResponse, error) {
	if spec.SlackV2 {
		return parseSlackV2TokenResponse(status, body)
	}
	if isFormContentType(contentType) {
		return parseFormTokenResponse(status, body)
	}
	return parseStandardJSONTokenResponse(status, body)
}

func isFormContentType(ct string) bool {
	mt, _, err := mime.ParseMediaType(ct)
	return err == nil && mt == "application/x-www-form-urlencoded"
}

func parseStandardJSONTokenResponse(status int, body []byte) (tokenResponse, error) {
	var raw struct {
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		TokenType        string `json:"token_type"`
		ExpiresIn        int64  `json:"expires_in"`
		Scope            string `json:"scope"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		if status >= 400 {
			return tokenResponse{}, &oauthError{StatusCode: status}
		}
		return tokenResponse{}, fmt.Errorf("decoding token JSON response: %w", err)
	}
	if status >= 400 || raw.Error != "" {
		return tokenResponse{}, &oauthError{
			StatusCode:  status,
			Code:        raw.Error,
			Description: raw.ErrorDescription,
		}
	}
	if raw.AccessToken == "" {
		return tokenResponse{}, fmt.Errorf("oauth token response missing access_token")
	}
	return tokenResponse{
		AccessToken:  raw.AccessToken,
		RefreshToken: raw.RefreshToken,
		TokenType:    normalizeTokenType(raw.TokenType),
		ExpiresIn:    raw.ExpiresIn,
		Scopes:       normalizeScopes([]string{raw.Scope}),
	}, nil
}

func parseFormTokenResponse(status int, body []byte) (tokenResponse, error) {
	vals, err := url.ParseQuery(string(body))
	if err != nil {
		if status >= 400 {
			return tokenResponse{}, &oauthError{StatusCode: status}
		}
		return tokenResponse{}, fmt.Errorf("decoding form token response: %w", err)
	}
	if status >= 400 || vals.Get("error") != "" {
		return tokenResponse{}, &oauthError{
			StatusCode:  status,
			Code:        vals.Get("error"),
			Description: vals.Get("error_description"),
		}
	}
	accessToken := vals.Get("access_token")
	if accessToken == "" {
		return tokenResponse{}, fmt.Errorf("oauth form token response missing access_token")
	}
	expiresIn, _ := strconv.ParseInt(vals.Get("expires_in"), 10, 64)
	return tokenResponse{
		AccessToken:  accessToken,
		RefreshToken: vals.Get("refresh_token"),
		TokenType:    normalizeTokenType(vals.Get("token_type")),
		ExpiresIn:    expiresIn,
		Scopes:       normalizeScopes([]string{vals.Get("scope")}),
	}, nil
}

// parseSlackV2TokenResponse parses Slack's OAuth v2 response format, which
// reports errors via {"ok": false, "error": "..."} on HTTP 200 and nests
// user tokens under authed_user (Implements: OAUTH-01).
func parseSlackV2TokenResponse(status int, body []byte) (tokenResponse, error) {
	var raw struct {
		OK           bool   `json:"ok"`
		Error        string `json:"error"`
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		Scope        string `json:"scope"`
		Team         struct {
			Name string `json:"name"`
		} `json:"team"`
		AuthedUser struct {
			ID           string `json:"id"`
			Scope        string `json:"scope"`
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			TokenType    string `json:"token_type"`
			ExpiresIn    int64  `json:"expires_in"`
		} `json:"authed_user"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		if status >= 400 {
			return tokenResponse{}, &oauthError{StatusCode: status}
		}
		return tokenResponse{}, fmt.Errorf("decoding slack v2 token response: %w", err)
	}
	if status >= 400 || !raw.OK {
		return tokenResponse{}, &oauthError{
			StatusCode: status,
			Code:       raw.Error,
		}
	}

	out := tokenResponse{
		AccessToken:  raw.AccessToken,
		RefreshToken: raw.RefreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    raw.ExpiresIn,
		Scopes:       normalizeScopes([]string{raw.Scope}),
		AccountHint:  cmp.Or(raw.Team.Name, raw.AuthedUser.ID),
	}
	if out.AccessToken == "" && raw.AuthedUser.AccessToken != "" {
		out.AccessToken = raw.AuthedUser.AccessToken
		out.RefreshToken = raw.AuthedUser.RefreshToken
		out.ExpiresIn = raw.AuthedUser.ExpiresIn
		out.Scopes = normalizeScopes([]string{raw.AuthedUser.Scope})
	}
	if out.AccessToken == "" {
		return tokenResponse{}, fmt.Errorf("slack v2 token response missing access_token")
	}
	return out, nil
}

func normalizeTokenType(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "bearer") {
		return "Bearer"
	}
	return raw
}

func computeExpiresAt(now time.Time, expiresIn int64) time.Time {
	if expiresIn <= 0 {
		return time.Time{}
	}
	return now.Add(time.Duration(expiresIn) * time.Second).UTC()
}

// fetchAccountLabel performs a best-effort GET against spec.UserInfoURL to
// label the connected account (email, login, userPrincipalName, etc.).
func fetchAccountLabel(ctx context.Context, client *http.Client, spec ProviderSpec, accessToken string) string {
	if spec.UserInfoURL == "" || accessToken == "" {
		return ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.UserInfoURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxUserInfoBytes))
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUserInfoBytes))
	if err != nil {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil {
		return ""
	}
	for _, key := range []string{"email", "mail", "userPrincipalName", "login", "user", "preferred_username", "name", "sub"} {
		if s, ok := fields[key].(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
	}
	return ""
}

// revokeRemoteToken performs a best-effort RFC 7009 token revocation POST.
func revokeRemoteToken(ctx context.Context, client *http.Client, spec ProviderSpec, token string) {
	if spec.RevokeURL == "" || token == "" {
		return
	}
	form := url.Values{"token": {token}}
	if spec.ClientID != "" {
		form.Set("client_id", spec.ClientID)
	}
	if spec.ClientSecret != "" {
		form.Set("client_secret", spec.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, spec.RevokeURL, strings.NewReader(form.Encode()))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if spec.SlackV2 {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
}
