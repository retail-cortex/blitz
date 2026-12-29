// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// Global plugin management wrappers on Settings (ConfigService)
// (spec_033_plugins PLG-30..PLG-32, PLG-50..PLG-55; .agents/specs/005 SRV-09).
// Implements: SRV-09, PLG-50, PLG-52, PLG-53, PLG-54, PLG-55

// InstalledPlugin describes a globally installed plugin returned by ConfigService.
// Implements: SRV-09, PLG-55
type InstalledPlugin struct {
	Name            string
	Version         string
	Description     string
	Author          string
	Homepage        string
	Source          string
	Dir             string
	Hash            string
	Enabled         bool
	Installed       time.Time
	Trusted         bool
	HashChanged     bool
	HasSymlink      bool
	ReviewWrites    bool
	AllowAgentTools bool
	RunsCode        bool
	Skills          []string
	Commands        []string
	Agents          []string
	Hooks           []string
	MCPServers      []string
	Summary         []string
	CLI             *api.PluginCLI
	OAuth           []api.PluginOAuthRequirement
	Index           *api.PluginIndexCapability
	IndexScopes     []string
	Problem         string
	ConfigParams    []PluginConfigParam
}

// PluginIndexQuotas holds hard storage quotas enforced on a plugin's isolated
// index (Implements: PIDX-09, PIDX-14).
type PluginIndexQuotas struct {
	MaxDocs     int
	MaxNodes    int
	MaxEdges    int
	MaxDocBytes int
}

// PluginIndexStatus summarizes one plugin's isolated search and graph index
// storage (Implements: PIDX-09, PIDX-14).
type PluginIndexStatus struct {
	Plugin      string
	Namespace   string
	Dir         string
	Open        bool
	Docs        int
	Nodes       int
	Edges       int
	Communities int
	Quotas      PluginIndexQuotas
}

// PluginConfigParam describes one dynamic configuration parameter for a plugin
// together with its resolved effective and inherited JSON values.
// Implements: SRV-09, PLG-55
type PluginConfigParam struct {
	Key                string
	DisplayName        string
	Description        string
	Type               string
	DefaultValueJSON   string
	ListValues         []string
	ValueJSON          string
	InheritedValueJSON string
	IsOverridden       bool
}

// PluginConfig is returned by Settings.GetPluginConfig and Settings.SetPluginConfig.
// Implements: SRV-09, PLG-55
type PluginConfig struct {
	Name             string
	Params           []PluginConfigParam
	WorkspaceEnabled string
	GlobalEnabled    bool
}

// PluginMarketplaceEntry describes one plugin offered by a marketplace index.
// Implements: SRV-09, PLG-55
type PluginMarketplaceEntry struct {
	Name        string
	Version     string
	Description string
	Source      string
	Hash        string
}

// PluginMarketplace describes a registered plugin marketplace.
// Implements: SRV-09, PLG-55
type PluginMarketplace struct {
	Name    string
	URL     string
	Plugins []PluginMarketplaceEntry
}

// InstalledPluginsList is returned by Settings.ListInstalledPlugins.
// Implements: SRV-09, PLG-55
type InstalledPluginsList struct {
	Plugins       []InstalledPlugin
	OrgPluginsOff bool
	Marketplaces  []PluginMarketplace
}

// InstallPluginOutcome is returned by Settings.InstallPlugin.
// Implements: SRV-09, PLG-55
type InstallPluginOutcome struct {
	NeedsConfirm  bool
	Review        *api.PluginReview
	Plugin        *InstalledPlugin
	OrgPluginsOff bool
}

// UpdatePluginsOutcome is returned by Settings.UpdatePlugins.
// Implements: SRV-09, PLG-55
type UpdatePluginsOutcome struct {
	Updated   []InstalledPlugin
	Available []api.PluginReview
	UpToDate  []string
	Problems  []string
}

// ListInstalledPlugins lists globally installed plugins, org policy state, and
// marketplaces (ConfigService.ListInstalledPlugins).
// Implements: SRV-09, PLG-55
func (s *Settings) ListInstalledPlugins(ctx context.Context) (*InstalledPluginsList, error) {
	res, err := s.c.ListInstalledPlugins(ctx, connect.NewRequest(&pb.ListInstalledPluginsRequest{}))
	if err != nil {
		return nil, fromAPI(err)
	}
	out := &InstalledPluginsList{
		Plugins:       make([]InstalledPlugin, 0, len(res.Msg.Plugins)),
		OrgPluginsOff: res.Msg.OrgPluginsOff,
		Marketplaces:  make([]PluginMarketplace, 0, len(res.Msg.Marketplaces)),
	}
	for _, p := range res.Msg.Plugins {
		out.Plugins = append(out.Plugins, installedPluginFromProto(p))
	}
	for _, m := range res.Msg.Marketplaces {
		out.Marketplaces = append(out.Marketplaces, marketplaceFromProto(m))
	}
	return out, nil
}

// InstallPlugin previews (confirm=false) or installs (confirm=true) a plugin
// from source (ConfigService.InstallPlugin).
// Implements: SRV-09, PLG-55
func (s *Settings) InstallPlugin(ctx context.Context, source string, confirm bool, expectedHash string) (*InstallPluginOutcome, error) {
	res, err := s.c.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{
		Source:       source,
		Confirm:      confirm,
		ExpectedHash: expectedHash,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	out := &InstallPluginOutcome{
		NeedsConfirm:  res.Msg.NeedsConfirm,
		Review:        pluginReviewFromProto(res.Msg.Review),
		OrgPluginsOff: res.Msg.OrgPluginsOff,
	}
	if res.Msg.Plugin != nil {
		p := installedPluginFromProto(res.Msg.Plugin)
		out.Plugin = &p
	}
	return out, nil
}

// UpdatePlugins previews (preview=true) or applies updates for all or named
// installed plugins (ConfigService.UpdatePlugins).
// Implements: SRV-09, PLG-55
func (s *Settings) UpdatePlugins(ctx context.Context, names []string, preview bool) (*UpdatePluginsOutcome, error) {
	res, err := s.c.UpdatePlugins(ctx, connect.NewRequest(&pb.UpdatePluginsRequest{
		Names:   names,
		Preview: preview,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	out := &UpdatePluginsOutcome{
		Updated:   make([]InstalledPlugin, 0, len(res.Msg.Updated)),
		Available: make([]api.PluginReview, 0, len(res.Msg.Available)),
		UpToDate:  res.Msg.UpToDate,
		Problems:  res.Msg.Problems,
	}
	for _, p := range res.Msg.Updated {
		out.Updated = append(out.Updated, installedPluginFromProto(p))
	}
	for _, rev := range res.Msg.Available {
		if r := pluginReviewFromProto(rev); r != nil {
			out.Available = append(out.Available, *r)
		}
	}
	return out, nil
}

// SetPluginEnabled toggles an installed plugin globally
// (ConfigService.SetPluginEnabled).
// Implements: SRV-09, PLG-55
func (s *Settings) SetPluginEnabled(ctx context.Context, name string, enabled bool) (*InstalledPlugin, error) {
	res, err := s.c.SetPluginEnabled(ctx, connect.NewRequest(&pb.SetPluginEnabledRequest{
		Name:    name,
		Enabled: enabled,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	p := installedPluginFromProto(res.Msg.Plugin)
	return &p, nil
}

// RemovePlugin removes an installed plugin and forgets its trust entry
// (ConfigService.RemovePlugin).
// Implements: SRV-09, PLG-55
func (s *Settings) RemovePlugin(ctx context.Context, name string) error {
	_, err := s.c.RemovePlugin(ctx, connect.NewRequest(&pb.RemovePluginRequest{Name: name}))
	return fromAPI(err)
}

// SetPluginPreferences updates per-plugin global review_writes and
// allow_agent_tools preferences (ConfigService.SetPluginPreferences).
// Implements: SRV-09, PLG-52, PLG-53, PLG-54, PLG-55
func (s *Settings) SetPluginPreferences(ctx context.Context, name string, reviewWrites, allowAgentTools *bool) (*InstalledPlugin, error) {
	res, err := s.c.SetPluginPreferences(ctx, connect.NewRequest(&pb.SetPluginPreferencesRequest{
		Name:            name,
		ReviewWrites:    reviewWrites,
		AllowAgentTools: allowAgentTools,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	p := installedPluginFromProto(res.Msg.Plugin)
	return &p, nil
}

// GetPluginReview fetches the trust audit card for plugin name
// (ConfigService.GetPluginReview).
// Implements: SRV-09, PLG-52, PLG-55
func (s *Settings) GetPluginReview(ctx context.Context, name, workspace string) (*api.PluginReview, error) {
	res, err := s.c.GetPluginReview(ctx, connect.NewRequest(&pb.GetPluginReviewRequest{
		Name:      name,
		Workspace: workspace,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return pluginReviewFromProto(res.Msg.Review), nil
}

// TrustPlugin records global hash-pinned trust for plugin name
// (ConfigService.TrustPlugin).
// Implements: SRV-09, PLG-52, PLG-55
func (s *Settings) TrustPlugin(ctx context.Context, name, hash, workspace string) (*api.PluginReview, error) {
	res, err := s.c.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{
		Name:      name,
		Hash:      hash,
		Workspace: workspace,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return pluginReviewFromProto(res.Msg.Review), nil
}

// RevokePluginTrust removes global trust for plugin name
// (ConfigService.RevokePluginTrust).
// Implements: SRV-09, PLG-52, PLG-55
func (s *Settings) RevokePluginTrust(ctx context.Context, name, workspace string) error {
	_, err := s.c.RevokePluginTrust(ctx, connect.NewRequest(&pb.RevokePluginTrustRequest{
		Name:      name,
		Workspace: workspace,
	}))
	return fromAPI(err)
}

// ListPluginMarketplaces lists configured plugin marketplaces
// (ConfigService.ListPluginMarketplaces).
// Implements: SRV-09, PLG-55
func (s *Settings) ListPluginMarketplaces(ctx context.Context) ([]PluginMarketplace, error) {
	res, err := s.c.ListPluginMarketplaces(ctx, connect.NewRequest(&pb.ListPluginMarketplacesRequest{}))
	if err != nil {
		return nil, fromAPI(err)
	}
	out := make([]PluginMarketplace, 0, len(res.Msg.Marketplaces))
	for _, m := range res.Msg.Marketplaces {
		out = append(out, marketplaceFromProto(m))
	}
	return out, nil
}

// AddPluginMarketplace registers a plugin marketplace index URL/path
// (ConfigService.AddPluginMarketplace).
// Implements: SRV-09, PLG-55
func (s *Settings) AddPluginMarketplace(ctx context.Context, url string) (*PluginMarketplace, error) {
	res, err := s.c.AddPluginMarketplace(ctx, connect.NewRequest(&pb.AddPluginMarketplaceRequest{Url: url}))
	if err != nil {
		return nil, fromAPI(err)
	}
	m := marketplaceFromProto(res.Msg.Marketplace)
	return &m, nil
}

// RemovePluginMarketplace forgets a plugin marketplace by name
// (ConfigService.RemovePluginMarketplace).
// Implements: SRV-09, PLG-55
func (s *Settings) RemovePluginMarketplace(ctx context.Context, name string) error {
	_, err := s.c.RemovePluginMarketplace(ctx, connect.NewRequest(&pb.RemovePluginMarketplaceRequest{Name: name}))
	return fromAPI(err)
}

// GetPluginConfig fetches dynamic configuration parameters, effective/inherited
// values, and enable state for an installed plugin in global (workspace == "")
// or workspace scope (ConfigService.GetPluginConfig).
// Implements: SRV-09, PLG-55
func (s *Settings) GetPluginConfig(ctx context.Context, name, workspace string) (*PluginConfig, error) {
	res, err := s.c.GetPluginConfig(ctx, connect.NewRequest(&pb.GetPluginConfigRequest{
		Name:      name,
		Workspace: workspace,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return &PluginConfig{
		Name:             res.Msg.Name,
		Params:           pluginConfigParamsFromProto(res.Msg.Params),
		WorkspaceEnabled: res.Msg.WorkspaceEnabled,
		GlobalEnabled:    res.Msg.GlobalEnabled,
	}, nil
}

// SetPluginConfig updates dynamic configuration parameters and/or workspace
// enable state for an installed plugin (ConfigService.SetPluginConfig).
// Implements: SRV-09, PLG-55
func (s *Settings) SetPluginConfig(ctx context.Context, name, workspace string, valuesJSON map[string]string, resetKeys []string, workspaceEnabled string) (*PluginConfig, error) {
	res, err := s.c.SetPluginConfig(ctx, connect.NewRequest(&pb.SetPluginConfigRequest{
		Name:             name,
		Workspace:        workspace,
		ValuesJson:       valuesJSON,
		ResetKeys:        resetKeys,
		WorkspaceEnabled: workspaceEnabled,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return &PluginConfig{
		Name:             res.Msg.Name,
		Params:           pluginConfigParamsFromProto(res.Msg.Params),
		WorkspaceEnabled: res.Msg.WorkspaceEnabled,
		GlobalEnabled:    res.Msg.GlobalEnabled,
	}, nil
}

// GetPluginIndexStatus returns isolated search/graph counts, quotas, and open
// status for an installed plugin (ConfigService.GetPluginIndexStatus).
// Implements: PIDX-09, PIDX-14
func (s *Settings) GetPluginIndexStatus(ctx context.Context, name string) (*PluginIndexStatus, error) {
	res, err := s.c.GetPluginIndexStatus(ctx, connect.NewRequest(&pb.GetPluginIndexStatusRequest{Name: name}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return pluginIndexStatusFromProto(res.Msg.Status), nil
}

// ClearPluginIndex closes open handles and purges the isolated index directory
// for an installed plugin (ConfigService.ClearPluginIndex).
// Implements: PIDX-09, PIDX-14
func (s *Settings) ClearPluginIndex(ctx context.Context, name string) (string, error) {
	res, err := s.c.ClearPluginIndex(ctx, connect.NewRequest(&pb.ClearPluginIndexRequest{Name: name}))
	if err != nil {
		return "", fromAPI(err)
	}
	return res.Msg.Namespace, nil
}

func pluginIndexStatusFromProto(st *pb.PluginIndexStatus) *PluginIndexStatus {
	if st == nil {
		return &PluginIndexStatus{}
	}
	out := &PluginIndexStatus{
		Plugin:      st.Plugin,
		Namespace:   st.Namespace,
		Dir:         st.Dir,
		Open:        st.Open,
		Docs:        int(st.Docs),
		Nodes:       int(st.Nodes),
		Edges:       int(st.Edges),
		Communities: int(st.Communities),
	}
	if st.Quotas != nil {
		out.Quotas = PluginIndexQuotas{
			MaxDocs:     int(st.Quotas.MaxDocs),
			MaxNodes:    int(st.Quotas.MaxNodes),
			MaxEdges:    int(st.Quotas.MaxEdges),
			MaxDocBytes: int(st.Quotas.MaxDocBytes),
		}
	}
	return out
}

func pluginConfigParamsFromProto(params []*pb.PluginConfigParam) []PluginConfigParam {
	if len(params) == 0 {
		return nil
	}
	out := make([]PluginConfigParam, 0, len(params))
	for _, p := range params {
		if p == nil {
			continue
		}
		out = append(out, PluginConfigParam{
			Key:                p.Key,
			DisplayName:        p.DisplayName,
			Description:        p.Description,
			Type:               p.Type,
			DefaultValueJSON:   p.DefaultValueJson,
			ListValues:         p.ListValues,
			ValueJSON:          p.ValueJson,
			InheritedValueJSON: p.InheritedValueJson,
			IsOverridden:       p.IsOverridden,
		})
	}
	return out
}

func installedPluginFromProto(p *pb.InstalledPlugin) InstalledPlugin {
	if p == nil {
		return InstalledPlugin{}
	}
	var installed time.Time
	if p.Installed != nil {
		installed = p.Installed.AsTime()
	}
	return InstalledPlugin{
		Name:            p.Name,
		Version:         p.Version,
		Description:     p.Description,
		Author:          p.Author,
		Homepage:        p.Homepage,
		Source:          p.Source,
		Dir:             p.Dir,
		Hash:            p.Hash,
		Enabled:         p.Enabled,
		Installed:       installed,
		Trusted:         p.Trusted,
		HashChanged:     p.HashChanged,
		HasSymlink:      p.HasSymlink,
		ReviewWrites:    p.ReviewWrites,
		AllowAgentTools: p.AllowAgentTools,
		RunsCode:        p.RunsCode,
		Skills:          p.Skills,
		Commands:        p.Commands,
		Agents:          p.Agents,
		Hooks:           p.Hooks,
		MCPServers:      p.McpServers,
		Summary:         p.Summary,
		CLI:             pluginCLIFromProto(p.Cli),
		OAuth:           pluginOAuthReqsFromProto(p.Oauth),
		Index:           pluginIndexCapFromProto(p.Index),
		IndexScopes:     p.IndexScopes,
		Problem:         p.Problem,
		ConfigParams:    pluginConfigParamsFromProto(p.ConfigParams),
	}
}

func marketplaceFromProto(m *pb.PluginMarketplace) PluginMarketplace {
	if m == nil {
		return PluginMarketplace{}
	}
	entries := make([]PluginMarketplaceEntry, len(m.Plugins))
	for i, e := range m.Plugins {
		entries[i] = PluginMarketplaceEntry{
			Name:        e.Name,
			Version:     e.Version,
			Description: e.Description,
			Source:      e.Source,
			Hash:        e.Hash,
		}
	}
	return PluginMarketplace{
		Name:    m.Name,
		URL:     m.Url,
		Plugins: entries,
	}
}
