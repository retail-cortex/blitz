// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/apps/cli/internal/tui"
	"github.com/retail-cortex/blitz/pkg/client"
	"github.com/retail-cortex/blitz/pkg/modelfacts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `blitz models forget` clears what Blitz learned of a model, by
// provider/model or a bare name under any provider (spec_056 CA-14).
func TestModelsForget(t *testing.T) {
	home := isolate(t)
	s := modelfacts.Open(modelfacts.Path(filepath.Join(home, ".blitz")))
	for _, k := range [][2]string{{"ollama", "gemma3"}, {"api", "gemma3"}, {"openai", "gpt-5"}} {
		_, err := s.Learn(k[0], k[1], modelfacts.Fact{Kind: modelfacts.NoTools, Why: "x", At: time.Now()})
		require.NoError(t, err)
	}
	out, err := runCLI(t, "models", "forget", "gemma3")
	require.NoError(t, err)
	assert.Contains(t, out, "api/gemma3, ollama/gemma3")
	out, err = runCLI(t, "models", "forget", "gemma3")
	require.NoError(t, err)
	assert.Contains(t, out, "hasn't learned anything about gemma3")
	assert.Len(t, modelfacts.Open(modelfacts.Path(filepath.Join(home, ".blitz"))).All(), 1)
	_, err = runCLI(t, "models", "forget")
	assert.Error(t, err, "a model is named")
}

func TestModelsCommand(t *testing.T) {
	isolate(t)
	_, err := runCLI(t, "models")
	assert.Equal(t, exitUsage, exitCodeFor(err), "no provider set up: %v", err)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "blitz config set-key <provider>", "names a command that exists (N26 cli-2#2)")
	out, err := runCLI(t, "models", "carrier-pigeon")
	assert.Equal(t, exitFailure, exitCodeFor(err))
	assert.Contains(t, out, `can't list its models: unknown provider "carrier-pigeon"`)
}

// blitz models lists each configured provider's models, with the prices
// Blitz knows and a note where only the configured model is known.
func TestModelsCommandLists(t *testing.T) {
	home := isolate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"object":"list","data":[{"id":"local-model","object":"model"},{"id":"gpt-4o","object":"model"}]}`)
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".blitz"), 0o700))
	settings := fmt.Sprintf("[llm]\nprovider = \"ollama\"\n[llm.openai]\nbase_url = %q\n[llm.azure]\nresource = \"res\"\nmodel = \"gpt-4o\"\n", srv.URL+"/v1")
	require.NoError(t, os.WriteFile(filepath.Join(home, ".blitz", ".env.toml"), []byte(settings), 0o600))
	out, err := runCLI(t, "models")
	require.NoError(t, err, out)
	assert.Contains(t, out, "ollama/local-model")
	assert.Regexp(t, `ollama/gpt-4o\s+\$[0-9.]+ in, \$[0-9.]+ out per million tokens`, out)
	assert.Contains(t, out, "(the configured model: azure's console lists the others)")
	assert.Contains(t, out, "azure/gpt-4o")

	_, err = runCLI(t, "-d", filepath.Join(t.TempDir(), "missing"), "models")
	assert.Equal(t, exitUsage, exitCodeFor(err))

	// --all lists all models, not only chat models.
	out, err = runCLI(t, "models", "--all")
	require.NoError(t, err, out)
	assert.Contains(t, out, "ollama/local-model")
}

func TestModelsServiceDown(t *testing.T) {
	isolate(t)
	inner := startShared
	startShared = func(context.Context, string) error { return errors.New("service down") }
	t.Cleanup(func() { startShared = inner })
	_, err := runCLI(t, "models")
	assert.ErrorContains(t, err, "service down")
}

func TestModelDeprecationFormattingAndColor(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		model    client.ListedModel
		wantSub  string
		wantWarn bool
		wantRed  bool
	}{
		{
			name:    "retired model with replacement",
			model:   client.ListedModel{ID: "gemini-4-argon", DeprecationDate: "2026-12-15", ReplacementModel: "gemini-4-carbon"},
			wantSub: "retired 2026-12-15 -> gemini-4-carbon",
			wantRed: true,
		},
		{
			name:    "imminent model within 30 days",
			model:   client.ListedModel{ID: "gpt-4o", DeprecationDate: "2027-01-14", ReplacementModel: "gpt-6-luna"},
			wantSub: "deprecated 2027-01-14 -> gpt-6-luna",
			wantRed: true,
		},
		{
			name:     "upcoming model over 30 days away",
			model:    client.ListedModel{ID: "gemini-3.1-flash-lite", DeprecationDate: "2027-05-07", ReplacementModel: "gemini-helium"},
			wantSub:  "deprecated 2027-05-07 -> gemini-helium",
			wantWarn: true,
		},
		{
			name:     "deprecated without replacement",
			model:    client.ListedModel{ID: "legacy", DeprecationDate: "2027-06-01"},
			wantSub:  "deprecated 2027-06-01",
			wantWarn: true,
		},
		{
			name:    "active model",
			model:   client.ListedModel{ID: "gemini-helium"},
			wantSub: "",
		},
	}

	prevColor := tui.ColorOn()
	tui.SetColor(true, nil)
	t.Cleanup(func() { tui.SetColor(prevColor, nil) })

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			about := modelAboutAt(tc.model, now)
			if tc.wantSub == "" {
				assert.Empty(t, about)
				assert.Empty(t, deprecationANSI(tc.model.DeprecationDate, now))
			} else {
				assert.Contains(t, about, tc.wantSub)
				gotANSI := deprecationANSI(tc.model.DeprecationDate, now)
				if tc.wantRed {
					assert.Equal(t, tui.Red, gotANSI)
				} else if tc.wantWarn {
					assert.Equal(t, tui.Yellow, gotANSI)
				}
			}
		})
	}

	// With color disabled, deprecationANSI returns empty so piped output has no escapes.
	tui.SetColor(false, nil)
	assert.Empty(t, deprecationANSI("2026-12-15", now))
	assert.Empty(t, deprecationANSI("2027-05-07", now))

	// End-to-end `blitz models --color=always` emits ANSI color around deprecated rows.
	home := isolate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"object":"list","data":[{"id":"gemini-helium"},{"id":"gpt-4o"}]}`)
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".blitz"), 0o700))
	settings := fmt.Sprintf("[llm]\nprovider = \"openai\"\n[llm.openai]\napi_key = \"sk-test\"\nbase_url = %q\nmodels = [\"gemini-helium\", \"gpt-4o\"]\n", srv.URL+"/v1")
	require.NoError(t, os.WriteFile(filepath.Join(home, ".blitz", ".env.toml"), []byte(settings), 0o600))

	out, err := runCLI(t, "--color=always", "models", "openai")
	require.NoError(t, err, out)
	assert.Contains(t, out, "2027-01-14 -> gpt-6-luna")
	assert.Contains(t, out, "\033[31m")
}
