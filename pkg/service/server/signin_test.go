// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/signin"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
)

// A sign-in's errors keep their reasons.
func TestSignInError(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{signin.ErrUnknownProvider, "UNKNOWN_PROVIDER"},
		{fmt.Errorf("x: %w", signin.ErrBadProfile), "INVALID_PROFILE"},
		{signin.ErrNoTool, "NO_TOOL"},
		{signin.ErrRunning, "SIGN_IN_RUNNING"},
		{errors.New("exit status 1"), "SIGN_IN_FAILED"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			assert.Equal(t, tt.want, errorInfo(signInError(tt.err)).GetReason())
		})
	}
	var ce *connect.Error
	require.ErrorAs(t, signInError(context.Canceled), &ce)
	assert.Equal(t, connect.CodeCanceled, ce.Code())
}

// After a sign-in, a workspace whose model couldn't be built is built
// again; one whose model works is left alone. A workspace that isn't a
// folder is refused.
func TestCredentialsChanged(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	var signedIn atomic.Bool
	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{NewModel: func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
			if !signedIn.Load() {
				return nil, errors.New("no credentials")
			}
			_, name := runtime.ParseModelRef(ref, "")
			return runtime.NewMockLLM(name), nil
		}})
	})
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	w, err := s.workspace(ctx, t.TempDir())
	require.NoError(t, err)
	require.Error(t, w.ModelErr())

	signedIn.Store(true)
	s.credentialsChanged(ctx)
	assert.NoError(t, w.ModelErr(), "built again with the new credentials")

	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	cc := pb.NewConfigServiceClient(http.DefaultClient, srv.URL)
	_, err = cc.GetSignIn(ctx, connect.NewRequest(&pb.GetSignInRequest{Workspace: "relative"}))
	assert.Error(t, err)
	_, err = cc.SignOut(ctx, connect.NewRequest(&pb.SignOutRequest{Workspace: "relative", Provider: "google"}))
	assert.Error(t, err)
	stream, err := cc.SignIn(ctx, connect.NewRequest(&pb.SignInRequest{Workspace: "relative", Provider: "google"}))
	require.NoError(t, err)
	for stream.Receive() {
	}
	assert.Error(t, stream.Err())
}

func isolateSignInEnv(t *testing.T, binDir string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("MODENV_PREFIX", "")
	t.Setenv("PATH", binDir)
	t.Setenv("SHELL", "/nonexistent")
	for _, k := range []string{
		"GOOGLE_APPLICATION_CREDENTIALS",
		"CLOUDSDK_CONFIG",
		"AWS_PROFILE",
		"AWS_ACCESS_KEY_ID",
		"AWS_CONFIG_FILE",
		"AWS_SHARED_CREDENTIALS_FILE",
		"AWS_WEB_IDENTITY_TOKEN_FILE",
		"AWS_CONTAINER_CREDENTIALS_FULL_URI",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
		"AWS_BEARER_TOKEN_BEDROCK",
		"AZURE_CLIENT_ID",
		"AZURE_FEDERATED_TOKEN_FILE",
		"IDENTITY_ENDPOINT",
		"MSI_ENDPOINT",
	} {
		t.Setenv(k, "")
	}
}

func writeFakeTool(t *testing.T, binDir, name, script string) {
	t.Helper()
	p := filepath.Join(binDir, name)
	require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755))
}

func newSignInClient(t *testing.T) pb.ConfigServiceClient {
	t.Helper()
	s := New(nil, WithConfigDir(t.TempDir()))
	t.Cleanup(func() { s.Close() })
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return pb.NewConfigServiceClient(http.DefaultClient, srv.URL)
}

func TestGetSignIn(t *testing.T) {
	binDir := t.TempDir()
	isolateSignInEnv(t, binDir)
	writeFakeTool(t, binDir, "gcloud", "exit 0")
	cc := newSignInClient(t)
	ws := t.TempDir()

	t.Run("all providers global scope", func(t *testing.T) {
		res, err := cc.GetSignIn(context.Background(), connect.NewRequest(&pb.GetSignInRequest{}))
		require.NoError(t, err)
		require.Len(t, res.Msg.Statuses, len(signin.Providers)+1)
		assert.Equal(t, "chatgpt", res.Msg.Statuses[len(signin.Providers)].Provider)
		assert.Equal(t, signin.Google, res.Msg.Statuses[0].Provider)
		assert.True(t, res.Msg.Statuses[0].ToolFound)
	})

	t.Run("single provider workspace scope", func(t *testing.T) {
		res, err := cc.GetSignIn(context.Background(), connect.NewRequest(&pb.GetSignInRequest{
			Workspace: ws,
			Provider:  signin.Google,
		}))
		require.NoError(t, err)
		require.Len(t, res.Msg.Statuses, 1)
		assert.Equal(t, "gcloud", res.Msg.Statuses[0].Tool)
	})

	errCases := []struct {
		name   string
		req    *pb.GetSignInRequest
		reason string
	}{
		{name: "unknown provider", req: &pb.GetSignInRequest{Provider: "bogus"}, reason: "UNKNOWN_PROVIDER"},
		{name: "invalid profile", req: &pb.GetSignInRequest{Provider: signin.AWS, Profile: "bad profile!"}, reason: "INVALID_PROFILE"},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cc.GetSignIn(context.Background(), connect.NewRequest(tc.req))
			require.Error(t, err)
			assert.Equal(t, tc.reason, errorInfo(err).GetReason())
		})
	}
}

func TestSignInStreamSuccess(t *testing.T) {
	binDir := t.TempDir()
	isolateSignInEnv(t, binDir)
	writeFakeTool(t, binDir, "gcloud", `echo "Visit https://example.com/auth code ABCD-1234"`)
	cc := newSignInClient(t)

	stream, err := cc.SignIn(context.Background(), connect.NewRequest(&pb.SignInRequest{
		Workspace: t.TempDir(),
		Provider:  signin.Google,
	}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = stream.Close() })

	var got []*pb.SignInResponse
	for stream.Receive() {
		got = append(got, stream.Msg())
	}
	require.NoError(t, stream.Err())
	require.Len(t, got, 2)
	assert.Equal(t, "https://example.com/auth", got[0].Url)
	assert.Equal(t, "ABCD-1234", got[0].Code)
	assert.True(t, got[1].Done)
	require.NotNil(t, got[1].Status)
	assert.Equal(t, signin.Google, got[1].Status.Provider)
}

func TestSignInStreamErrors(t *testing.T) {
	binDir := t.TempDir()
	isolateSignInEnv(t, binDir)
	writeFakeTool(t, binDir, "gcloud", `echo "auth failed"; exit 1`)
	cc := newSignInClient(t)

	cases := []struct {
		name     string
		provider string
		reason   string
	}{
		{name: "tool exits non-zero", provider: signin.Google, reason: "SIGN_IN_FAILED"},
		{name: "missing tool", provider: signin.Anthropic, reason: "NO_TOOL"},
		{name: "unknown provider", provider: "bogus", reason: "UNKNOWN_PROVIDER"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stream, err := cc.SignIn(context.Background(), connect.NewRequest(&pb.SignInRequest{Provider: tc.provider}))
			require.NoError(t, err)
			for stream.Receive() {
			}
			require.Error(t, stream.Err())
			assert.Equal(t, tc.reason, errorInfo(stream.Err()).GetReason())
		})
	}
}

func TestSignOut(t *testing.T) {
	binDir := t.TempDir()
	isolateSignInEnv(t, binDir)
	writeFakeTool(t, binDir, "gcloud", "exit 0")
	writeFakeTool(t, binDir, "aws", "exit 1")
	cc := newSignInClient(t)

	t.Run("success", func(t *testing.T) {
		res, err := cc.SignOut(context.Background(), connect.NewRequest(&pb.SignOutRequest{
			Workspace: t.TempDir(),
			Provider:  signin.Google,
		}))
		require.NoError(t, err)
		require.NotNil(t, res.Msg.Status)
		assert.Equal(t, signin.Google, res.Msg.Status.Provider)
	})

	errCases := []struct {
		name     string
		provider string
		reason   string
	}{
		{name: "tool fails", provider: signin.AWS, reason: "SIGN_IN_FAILED"},
		{name: "missing tool", provider: signin.Anthropic, reason: "NO_TOOL"},
		{name: "unknown provider", provider: "bogus", reason: "UNKNOWN_PROVIDER"},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cc.SignOut(context.Background(), connect.NewRequest(&pb.SignOutRequest{Provider: tc.provider}))
			require.Error(t, err)
			assert.Equal(t, tc.reason, errorInfo(err).GetReason())
		})
	}
}
