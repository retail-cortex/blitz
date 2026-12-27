// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/oauth"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/retail-cortex/blitz/pkg/secrets"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// OAuth 2.0 provider management RPCs on ConfigService
// (.agents/specs/022-oauth-providers.md; Implements: OAUTH-12, OAUTH-13).

// WithOAuth attaches the shared OAuth 2.0 token manager and scoped loopback
// token broker owned by the daemon process (Implements: OAUTH-11, OAUTH-13).
func WithOAuth(mgr *oauth.Manager, broker *oauth.TokenBroker) Option {
	return func(s *Server) {
		s.oauthMgr = mgr
		s.oauthBrk = broker
	}
}

// oauthManager returns the configured OAuth manager, lazily creating a default
// one backed by the server's configDir and secrets store when WithOAuth was
// not supplied (for example, in tests).
func (s *Server) oauthManager() *oauth.Manager {
	s.oauthMu.Lock()
	defer s.oauthMu.Unlock()
	if s.oauthMgr != nil {
		return s.oauthMgr
	}
	cfgDir := s.configDir
	s.oauthMgr = oauth.NewManager(
		oauth.WithStore(secrets.Default(config.ConfigDir(cfgDir))),
		oauth.WithConfigLoader(func() config.OAuthConfig {
			if cfg, err := config.Load(cfgDir); err == nil {
				return cfg.OAuth
			}
			return config.OAuthConfig{}
		}),
	)
	return s.oauthMgr
}

// beginOAuthConnect enforces at most one concurrent OAuthConnect flow per
// provider ID (Implements: OAUTH-13).
func (s *Server) beginOAuthConnect(providerID string) (func(), bool) {
	s.oauthMu.Lock()
	defer s.oauthMu.Unlock()
	if s.oauthFlows == nil {
		s.oauthFlows = make(map[string]bool)
	}
	if s.oauthFlows[providerID] {
		return nil, false
	}
	s.oauthFlows[providerID] = true
	return func() {
		s.oauthMu.Lock()
		delete(s.oauthFlows, providerID)
		s.oauthMu.Unlock()
	}, true
}

func (h configService) ListOAuthProviders(context.Context, req[pb.ListOAuthProvidersRequest]) (*connect.Response[pb.ListOAuthProvidersResponse], error) {
	mgr := h.s.oauthManager()
	statuses := mgr.ListStatuses()
	usedBy := h.installedPluginOAuthUsers()

	out := &pb.ListOAuthProvidersResponse{
		Providers: make([]*pb.OAuthProviderStatus, 0, len(statuses)),
	}
	for _, st := range statuses {
		if out.SecretStoreKind == "" && st.StoreKind != "" {
			out.SecretStoreKind = st.StoreKind
		}
		out.Providers = append(out.Providers, oauthStatusToProto(st, usedBy[st.Provider]))
	}
	return ok(out)
}

func validateOAuthID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if !config.ValidOAuthProviderID(id) {
		return "", invalid(fmt.Errorf("invalid OAuth provider ID %q: must match ^[a-z0-9][a-z0-9_-]{0,31}$", id))
	}
	return id, nil
}

func (h configService) SaveOAuthProvider(_ context.Context, r req[pb.SaveOAuthProviderRequest]) (*connect.Response[pb.SaveOAuthProviderResponse], error) {
	if r.Msg.Provider == nil {
		return nil, invalid(errors.New("provider is required"))
	}
	id, err := validateOAuthID(r.Msg.Provider.Id)
	if err != nil {
		return nil, err
	}
	cfg := oauthConfigInputFromProto(r.Msg.Provider)
	if sec := strings.TrimSpace(cfg.ClientSecret); strings.HasPrefix(sec, secrets.RefPrefix) {
		expectedRef := secrets.Ref("oauth-client-secret-" + id)
		if sec != expectedRef {
			return nil, invalid(fmt.Errorf("invalid client_secret keychain reference: only %q is allowed", expectedRef))
		}
	}
	mgr := h.s.oauthManager()
	if err := mgr.ValidateProviderConfig(id, cfg); err != nil {
		return nil, oauthError(err)
	}
	// Stores any non-empty client_secret in pkg/secrets and writes a keychain:
	// reference in ~/.blitz/.env.toml; never echoes client_secret back (OAUTH-12).
	path, err := config.SaveOAuthProvider(h.s.configDir, id, cfg)
	if err != nil {
		return nil, invalid(err)
	}
	st, err := mgr.Status(id)
	if err != nil {
		return nil, oauthError(err)
	}
	usedBy := h.installedPluginOAuthUsers()
	return ok(&pb.SaveOAuthProviderResponse{
		Provider: oauthStatusToProto(st, usedBy[st.Provider]),
		Path:     path,
	})
}

func (h configService) RemoveOAuthProvider(ctx context.Context, r req[pb.RemoveOAuthProviderRequest]) (*connect.Response[pb.RemoveOAuthProviderResponse], error) {
	id, err := validateOAuthID(r.Msg.Id)
	if err != nil {
		return nil, err
	}
	mgr := h.s.oauthManager()
	if _, err := mgr.Status(id); err != nil {
		return nil, oauthError(err)
	}
	// Disconnect before deleting config so any RevokeURL is honored and stored
	// credentials are purged cleanly (OAUTH-12, OAUTH-13).
	_ = mgr.Disconnect(ctx, id)
	path, err := config.RemoveOAuthProvider(h.s.configDir, id)
	if err != nil {
		return nil, invalid(err)
	}
	return ok(&pb.RemoveOAuthProviderResponse{Path: path})
}

func (h configService) OAuthConnect(ctx context.Context, r req[pb.OAuthConnectRequest], stream *connect.ServerStream[pb.OAuthConnectResponse]) error {
	providerID := strings.TrimSpace(r.Msg.ProviderId)
	if providerID == "" {
		return invalid(errors.New("provider_id is required"))
	}
	end, acquired := h.s.beginOAuthConnect(providerID)
	if !acquired {
		return apiError(connect.CodeAlreadyExists, "SIGN_IN_RUNNING", fmt.Errorf("an OAuth connection for %q is already in progress", providerID))
	}
	defer end()

	connectCtx, cancelConnect := context.WithCancel(ctx)
	defer cancelConnect()

	var sendErr error
	st, err := h.s.oauthManager().Connect(connectCtx, providerID, r.Msg.Scopes, func(authURL string) {
		if err := stream.Send(&pb.OAuthConnectResponse{AuthUrl: authURL}); err != nil {
			sendErr = err
			cancelConnect()
		}
	}, nil)
	if sendErr != nil {
		return sendErr
	}
	if err != nil {
		return oauthError(err)
	}
	usedBy := h.installedPluginOAuthUsers()
	return stream.Send(&pb.OAuthConnectResponse{
		Done:   true,
		Status: oauthStatusToProto(st, usedBy[st.Provider]),
	})
}

func (h configService) OAuthDisconnect(ctx context.Context, r req[pb.OAuthDisconnectRequest]) (*connect.Response[pb.OAuthDisconnectResponse], error) {
	providerID := strings.TrimSpace(r.Msg.ProviderId)
	if providerID == "" {
		return nil, invalid(errors.New("provider_id is required"))
	}
	mgr := h.s.oauthManager()
	if err := mgr.Disconnect(ctx, providerID); err != nil {
		return nil, oauthError(err)
	}
	st, err := mgr.Status(providerID)
	if err != nil {
		return nil, oauthError(err)
	}
	usedBy := h.installedPluginOAuthUsers()
	return ok(&pb.OAuthDisconnectResponse{
		Status: oauthStatusToProto(st, usedBy[st.Provider]),
	})
}

func oauthError(err error) error {
	if err == nil {
		return nil
	}
	if mapped := toAPIOAuthError(err); mapped != nil {
		return mapped
	}
	if errors.Is(err, context.Canceled) {
		return connect.NewError(connect.CodeCanceled, err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return connect.NewError(connect.CodeDeadlineExceeded, err)
	}
	return apiError(connect.CodeFailedPrecondition, "SIGN_IN_FAILED", err)
}

func oauthConfigInputFromProto(in *pb.OAuthProviderConfigInput) config.OAuthProviderConfig {
	cfg := config.OAuthProviderConfig{
		DisplayName:  in.DisplayName,
		Preset:       in.Preset,
		AuthURL:      in.AuthUrl,
		TokenURL:     in.TokenUrl,
		RevokeURL:    in.RevokeUrl,
		UserInfoURL:  in.UserInfoUrl,
		ClientID:     in.ClientId,
		ClientSecret: in.ClientSecret,
		Scopes:       slices.Clone(in.Scopes),
		RedirectPort: int(in.RedirectPort),
	}
	if in.Pkce != nil {
		v := *in.Pkce
		cfg.PKCE = &v
	}
	if len(in.ExtraAuthParams) > 0 {
		cfg.ExtraAuthParams = maps.Clone(in.ExtraAuthParams)
	}
	return cfg
}

func oauthStatusToProto(st oauth.Status, usedBy []string) *pb.OAuthProviderStatus {
	var updatedAt int64
	if !st.UpdatedAt.IsZero() {
		updatedAt = st.UpdatedAt.Unix()
	}
	out := &pb.OAuthProviderStatus{
		Id:              st.Provider,
		DisplayName:     st.DisplayName,
		Preset:          st.Preset,
		Configured:      st.Configured,
		HasClientId:     st.Configured,
		HasClientSecret: st.HasClientSecret,
		AuthUrl:         st.AuthURL,
		TokenUrl:        st.TokenURL,
		RevokeUrl:       st.RevokeURL,
		UserInfoUrl:     st.UserInfoURL,
		Scopes:          slices.Clone(st.DefaultScopes),
		Pkce:            st.PKCE,
		RedirectPort:    int32(st.RedirectPort),
		Connected:       st.Connected,
		ReauthRequired:  st.NeedsReauth,
		Account:         st.Account,
		GrantedScopes:   slices.Clone(st.Scopes),
		UsedByPlugins:   slices.Clone(usedBy),
		SecretStoreKind: st.StoreKind,
		IsCustom:        !st.BuiltIn,
		UpdatedAt:       updatedAt,
	}
	if len(st.ExtraAuthParams) > 0 {
		out.ExtraAuthParams = maps.Clone(st.ExtraAuthParams)
	}
	return out
}

// installedPluginOAuthUsers maps each OAuth provider ID to the sorted names of
// installed plugins declaring it in plugin.toml [[oauth]] (Implements: OAUTH-13).
func (h configService) installedPluginOAuthUsers() map[string][]string {
	store := h.s.pluginStore()
	installed, err := store.List()
	if err != nil || len(installed) == 0 {
		return nil
	}
	byProvider := make(map[string][]string)
	for _, inst := range installed {
		p, err := plugins.Read(store.PluginDir(inst))
		if err != nil || len(p.OAuth) == 0 {
			continue
		}
		for _, req := range p.OAuth {
			if !slices.Contains(byProvider[req.Provider], inst.Name) {
				byProvider[req.Provider] = append(byProvider[req.Provider], inst.Name)
			}
		}
	}
	for id := range byProvider {
		slices.Sort(byProvider[id])
	}
	return byProvider
}
