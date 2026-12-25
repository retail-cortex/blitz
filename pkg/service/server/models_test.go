// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/enterprise"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newModelsTestClient(t *testing.T, cfgDir string) pb.ConfigServiceClient {
	t.Helper()
	s := New(nil, WithConfigDir(cfgDir))
	t.Cleanup(func() { s.Close() })
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return pb.NewConfigServiceClient(http.DefaultClient, srv.URL)
}

func TestListModelsWorkspaceMenuAndMetadata(t *testing.T) {
	orig := listModels
	t.Cleanup(func() { listModels = orig })
	listModels = func(_ context.Context, _ *config.Config, _ ...string) []runtime.ProviderModels {
		return []runtime.ProviderModels{{
			Provider: "gemini",
			Models: []runtime.ListedModel{{
				ID:               "gemini-2.5-pro",
				DisplayName:      "Gemini 2.5 Pro",
				Default:          true,
				Caps:             &enterprise.Capabilities{Tools: true, Images: true, Thinking: true, Context: 128000},
				Price:            &config.ModelPrice{InputPerMTok: 1.25, OutputPerMTok: 5.0},
				DeprecationDate:  "2026-12-01",
				ReplacementModel: "gemini-3.1-pro-preview",
			}},
		}}
	}

	cc := newModelsTestClient(t, t.TempDir())
	ws := t.TempDir()
	res, err := cc.ListModels(context.Background(), connect.NewRequest(&pb.ListModelsRequest{
		Workspace: ws,
		ChatOnly:  true,
		Menu:      true,
	}))
	require.NoError(t, err)
	require.Len(t, res.Msg.Providers, 1)
	require.Len(t, res.Msg.Providers[0].Models, 1)
	m := res.Msg.Providers[0].Models[0]
	assert.Equal(t, "gemini-2.5-pro", m.Id)
	require.NotNil(t, m.Capabilities)
	assert.True(t, m.Capabilities.Tools)
	assert.Equal(t, int32(128000), m.Capabilities.Context)
	assert.True(t, m.HasPrice)
	assert.InDelta(t, 1.25, m.InputPerMtok, 1e-6)
	assert.InDelta(t, 5.0, m.OutputPerMtok, 1e-6)
	assert.Equal(t, "2026-12-01", m.DeprecationDate)
	assert.Equal(t, "gemini-3.1-pro-preview", m.ReplacementModel)
}

func TestCheckApiKeyWorkspaceScope(t *testing.T) {
	orig := listModels
	t.Cleanup(func() { listModels = orig })
	listModels = func(_ context.Context, _ *config.Config, providers ...string) []runtime.ProviderModels {
		return []runtime.ProviderModels{{
			Provider: providers[0],
			Models:   []runtime.ListedModel{{ID: "gpt-4.1"}},
		}}
	}

	cc := newModelsTestClient(t, t.TempDir())
	ws := t.TempDir()
	res, err := cc.CheckApiKey(context.Background(), connect.NewRequest(&pb.CheckApiKeyRequest{
		Workspace: ws,
		Provider:  "openai",
		Key:       "sk-test-123",
	}))
	require.NoError(t, err)
	assert.True(t, res.Msg.Works)
	assert.Equal(t, []string{"gpt-4.1"}, res.Msg.Models)
}

func TestModelsConfigLoadErrors(t *testing.T) {
	cfgDir := t.TempDir()
	ws := t.TempDir()
	wsCfg := filepath.Join(config.WorkspaceSettingsDir(cfgDir, ws), ".env.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(wsCfg), 0o700))
	require.NoError(t, os.WriteFile(wsCfg, []byte("[[[ broken toml"), 0o600))

	cc := newModelsTestClient(t, cfgDir)
	ctx := context.Background()

	cases := []struct {
		name string
		call func() error
	}{
		{
			name: "ListModels corrupt workspace config",
			call: func() error {
				_, err := cc.ListModels(ctx, connect.NewRequest(&pb.ListModelsRequest{Workspace: ws}))
				return err
			},
		},
		{
			name: "CheckApiKey corrupt workspace config",
			call: func() error {
				_, err := cc.CheckApiKey(ctx, connect.NewRequest(&pb.CheckApiKeyRequest{
					Workspace: ws,
					Provider:  "gemini",
					Key:       "key-1",
				}))
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(tc.call()))
		})
	}
}
