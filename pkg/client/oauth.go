// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/i18n"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// OAuth 2.0 provider management wrappers on Settings (ConfigService)
// (.agents/specs/022-oauth-providers.md; Implements: OAUTH-12, OAUTH-13).

// OAuthProviderStatus describes a built-in or custom OAuth 2.0 provider's
// configuration, connection state, granted scopes, and consuming plugins.
// Client secrets are never returned (Implements: OAUTH-12, OAUTH-13).
type OAuthProviderStatus struct {
	ID              string
	DisplayName     string
	Preset          string
	Configured      bool
	HasClientID     bool
	HasClientSecret bool
	AuthURL         string
	TokenURL        string
	RevokeURL       string
	UserInfoURL     string
	Scopes          []string
	PKCE            bool
	RedirectPort    int
	Connected       bool
	ReauthRequired  bool
	Account         string
	GrantedScopes   []string
	UsedByPlugins   []string
	SecretStoreKind string
	ExtraAuthParams map[string]string
	IsCustom        bool
	UpdatedAt       time.Time
}

// OAuthProviderConfigInput configures a global OAuth 2.0 provider or preset
// override for Settings.SaveOAuthProvider (Implements: OAUTH-12, OAUTH-13).
type OAuthProviderConfigInput struct {
	ID              string
	DisplayName     string
	Preset          string
	AuthURL         string
	TokenURL        string
	RevokeURL       string
	UserInfoURL     string
	ClientID        string
	ClientSecret    string
	Scopes          []string
	PKCE            *bool
	RedirectPort    int
	ExtraAuthParams map[string]string
}

// ListOAuthProviders lists all built-in and custom OAuth 2.0 providers with
// their configuration, connection status, and consuming plugins
// (ConfigService.ListOAuthProviders; Implements: OAUTH-13).
func (s *Settings) ListOAuthProviders(ctx context.Context) ([]OAuthProviderStatus, error) {
	res, err := s.c.ListOAuthProviders(ctx, connect.NewRequest(&pb.ListOAuthProvidersRequest{}))
	if err != nil {
		return nil, fromAPI(err)
	}
	out := make([]OAuthProviderStatus, 0, len(res.Msg.Providers))
	for _, p := range res.Msg.Providers {
		out = append(out, oauthProviderStatusFromProto(p))
	}
	return out, nil
}

// SaveOAuthProvider creates or updates a global OAuth 2.0 provider or preset
// override in ~/.blitz/.env.toml, returning the updated status and written file
// path (ConfigService.SaveOAuthProvider; Implements: OAUTH-12, OAUTH-13).
func (s *Settings) SaveOAuthProvider(ctx context.Context, input OAuthProviderConfigInput) (OAuthProviderStatus, string, error) {
	res, err := s.c.SaveOAuthProvider(ctx, connect.NewRequest(&pb.SaveOAuthProviderRequest{
		Provider: oauthProviderConfigInputToProto(input),
	}))
	if err != nil {
		return OAuthProviderStatus{}, "", fromAPI(err)
	}
	return oauthProviderStatusFromProto(res.Msg.Provider), res.Msg.Path, nil
}

// RemoveOAuthProvider removes a custom OAuth 2.0 provider or preset override
// and its stored client secret, returning the updated config file path
// (ConfigService.RemoveOAuthProvider; Implements: OAUTH-12, OAUTH-13).
func (s *Settings) RemoveOAuthProvider(ctx context.Context, id string) (string, error) {
	res, err := s.c.RemoveOAuthProvider(ctx, connect.NewRequest(&pb.RemoveOAuthProviderRequest{
		Id: id,
	}))
	if err != nil {
		return "", fromAPI(err)
	}
	return res.Msg.Path, nil
}

// OAuthConnect runs an interactive OAuth 2.0 PKCE S256 loopback authorization
// flow for providerID, invoking onAuthURL with the authorization URL to open
// and returning the updated provider status on completion
// (ConfigService.OAuthConnect; Implements: OAUTH-13).
func (s *Settings) OAuthConnect(ctx context.Context, providerID string, scopes []string, onAuthURL func(authURL string)) (OAuthProviderStatus, error) {
	stream, err := s.c.OAuthConnect(ctx, connect.NewRequest(&pb.OAuthConnectRequest{
		ProviderId: providerID,
		Scopes:     slices.Clone(scopes),
	}))
	if err != nil {
		return OAuthProviderStatus{}, fromAPI(err)
	}
	defer stream.Close()
	for stream.Receive() {
		m := stream.Msg()
		if m.Done {
			return oauthProviderStatusFromProto(m.Status), nil
		}
		if m.AuthUrl != "" && onAuthURL != nil {
			onAuthURL(m.AuthUrl)
		}
	}
	if err := stream.Err(); err != nil {
		return OAuthProviderStatus{}, fromAPI(err)
	}
	return OAuthProviderStatus{}, errors.New(i18n.T("attached.sign_in_unfinished"))
}

// OAuthDisconnect revokes (best-effort) and purges stored credentials for
// providerID, returning its updated status (ConfigService.OAuthDisconnect;
// Implements: OAUTH-13).
func (s *Settings) OAuthDisconnect(ctx context.Context, providerID string) (OAuthProviderStatus, error) {
	res, err := s.c.OAuthDisconnect(ctx, connect.NewRequest(&pb.OAuthDisconnectRequest{
		ProviderId: providerID,
	}))
	if err != nil {
		return OAuthProviderStatus{}, fromAPI(err)
	}
	return oauthProviderStatusFromProto(res.Msg.Status), nil
}

func oauthProviderConfigInputToProto(in OAuthProviderConfigInput) *pb.OAuthProviderConfigInput {
	out := &pb.OAuthProviderConfigInput{
		Id:           in.ID,
		DisplayName:  in.DisplayName,
		Preset:       in.Preset,
		AuthUrl:      in.AuthURL,
		TokenUrl:     in.TokenURL,
		RevokeUrl:    in.RevokeURL,
		UserInfoUrl:  in.UserInfoURL,
		ClientId:     in.ClientID,
		ClientSecret: in.ClientSecret,
		Scopes:       slices.Clone(in.Scopes),
		RedirectPort: int32(in.RedirectPort),
	}
	if in.PKCE != nil {
		v := *in.PKCE
		out.Pkce = &v
	}
	if len(in.ExtraAuthParams) > 0 {
		out.ExtraAuthParams = maps.Clone(in.ExtraAuthParams)
	}
	return out
}

func oauthProviderStatusFromProto(p *pb.OAuthProviderStatus) OAuthProviderStatus {
	if p == nil {
		return OAuthProviderStatus{}
	}
	var updatedAt time.Time
	if p.UpdatedAt != 0 {
		updatedAt = time.Unix(p.UpdatedAt, 0).UTC()
	}
	out := OAuthProviderStatus{
		ID:              p.Id,
		DisplayName:     p.DisplayName,
		Preset:          p.Preset,
		Configured:      p.Configured,
		HasClientID:     p.HasClientId,
		HasClientSecret: p.HasClientSecret,
		AuthURL:         p.AuthUrl,
		TokenURL:        p.TokenUrl,
		RevokeURL:       p.RevokeUrl,
		UserInfoURL:     p.UserInfoUrl,
		Scopes:          slices.Clone(p.Scopes),
		PKCE:            p.Pkce,
		RedirectPort:    int(p.RedirectPort),
		Connected:       p.Connected,
		ReauthRequired:  p.ReauthRequired,
		Account:         p.Account,
		GrantedScopes:   slices.Clone(p.GrantedScopes),
		UsedByPlugins:   slices.Clone(p.UsedByPlugins),
		SecretStoreKind: p.SecretStoreKind,
		IsCustom:        p.IsCustom,
		UpdatedAt:       updatedAt,
	}
	if len(p.ExtraAuthParams) > 0 {
		out.ExtraAuthParams = maps.Clone(p.ExtraAuthParams)
	}
	return out
}
