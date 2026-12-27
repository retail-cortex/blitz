// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	goruntime "runtime"
	"strings"
	"text/tabwriter"

	"github.com/retail-cortex/blitz/pkg/client"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/i18n"
	"github.com/retail-cortex/blitz/pkg/oauth"
	"github.com/spf13/cobra"
)

// oauthSettingsClient is the narrow consumer-side interface for OAuth 2.0
// provider management on pkg/client's Settings (Implements: OAUTH-15).
type oauthSettingsClient interface {
	ListOAuthProviders(ctx context.Context) ([]client.OAuthProviderStatus, error)
	SaveOAuthProvider(ctx context.Context, input client.OAuthProviderConfigInput) (client.OAuthProviderStatus, string, error)
	RemoveOAuthProvider(ctx context.Context, id string) (string, error)
	OAuthConnect(ctx context.Context, providerID string, scopes []string, onAuthURL func(authURL string)) (client.OAuthProviderStatus, error)
	OAuthDisconnect(ctx context.Context, providerID string) (client.OAuthProviderStatus, error)
}

// attachOAuthSettings connects to blitzd's ConfigService for OAuth operations
// (a seam for unit tests; Implements: OAUTH-15).
var attachOAuthSettings = func(ctx context.Context) (oauthSettingsClient, error) {
	sock, err := ensureService(ctx)
	if err != nil {
		return nil, err
	}
	return client.AttachSettings(sock), nil
}

// oauthOpenBrowser launches the system browser for OAuth login (a seam for
// unit tests; Implements: OAUTH-15).
var oauthOpenBrowser = openBrowser

// oauthIsHeadless reports whether the current terminal session cannot launch a
// local desktop browser (a seam for unit tests; Implements: OAUTH-15).
var oauthIsHeadless = func() bool {
	return isHeadlessBrowserEnv(goruntime.GOOS, os.Getenv)
}

type oauthAddOptions struct {
	authURL           string
	tokenURL          string
	clientID          string
	displayName       string
	clientSecretStdin bool
	scopes            []string
	revokeURL         string
	userInfoURL       string
	redirectPort      int
	noPKCE            bool
}

// newOAuthCommand is `blitz oauth list|login|logout|add|remove`: manages
// built-in and custom OAuth 2.0 providers through blitzd
// (.agents/specs/022-oauth-providers.md; Implements: OAUTH-15).
func newOAuthCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "oauth",
		Short: "Manage OAuth 2.0 providers and plugin accounts",
		Long: `Lists, connects, disconnects, adds, and removes built-in and custom OAuth 2.0
providers managed by the Blitz service. Tokens are stored in the OS keychain
and exposed only to plugins that declare them.`,
		Example: `  blitz oauth list
  blitz oauth login google
  blitz oauth login github --scope repo --no-browser
  blitz oauth logout google
  blitz oauth add acme --auth-url https://auth.acme.example/authorize --token-url https://auth.acme.example/token --client-id my-id
  blitz oauth remove acme`,
	}

	cmd.AddCommand(
		newOAuthListCommand(),
		newOAuthLoginCommand(),
		newOAuthLogoutCommand(),
		newOAuthAddCommand(),
		asksBeforeRemove(newOAuthRemoveCommand(), removeQuestion("remove.oauth")),
	)
	return cmd
}

func newOAuthListCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List OAuth 2.0 providers, statuses, accounts, scopes, and consuming plugins",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := attachOAuthSettings(cmd.Context())
			if err != nil {
				return err
			}
			list, err := s.ListOAuthProviders(cmd.Context())
			if err != nil {
				return oauthCommandError(err)
			}
			return writeOAuthProvidersTable(cmd.OutOrStdout(), list)
		},
	}
}

func newOAuthLoginCommand() *cobra.Command {
	var scopes []string
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "login <provider>",
		Short: "Connect an OAuth 2.0 provider in the browser",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runOAuthLogin(cmd, args[0], scopes, noBrowser)
		},
	}
	cmd.Flags().StringSliceVar(&scopes, "scope", nil, "Additional OAuth scope to request (repeatable or comma-separated)")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "Print the authorization URL instead of opening the system browser")
	return cmd
}

func newOAuthLogoutCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "logout <provider>",
		Short: "Disconnect an OAuth 2.0 provider and clear stored credentials",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			provider := strings.TrimSpace(args[0])
			s, err := attachOAuthSettings(cmd.Context())
			if err != nil {
				return err
			}
			st, err := s.OAuthDisconnect(cmd.Context(), provider)
			if err != nil {
				return oauthCommandError(err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), i18n.T("oauth.cli_disconnected", "provider", cmp.Or(st.ID, provider)))
			return nil
		},
	}
}

func newOAuthAddCommand() *cobra.Command {
	var opts oauthAddOptions
	cmd := &cobra.Command{
		Use:   "add <id>",
		Short: "Add a custom OAuth 2.0 provider or override a built-in preset",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runOAuthAdd(cmd, args[0], opts)
		},
	}
	cmd.Flags().StringVar(&opts.authURL, "auth-url", "", "Authorization endpoint URL (HTTPS)")
	cmd.Flags().StringVar(&opts.tokenURL, "token-url", "", "Token endpoint URL (HTTPS)")
	cmd.Flags().StringVar(&opts.clientID, "client-id", "", "OAuth 2.0 client ID")
	cmd.Flags().StringVar(&opts.displayName, "display-name", "", "Display name for the provider")
	cmd.Flags().BoolVar(&opts.clientSecretStdin, "client-secret-stdin", false, "Read the OAuth client secret from stdin (never passed as a flag)")
	cmd.Flags().StringSliceVar(&opts.scopes, "scope", nil, "Default OAuth scope (repeatable or comma-separated)")
	cmd.Flags().StringVar(&opts.revokeURL, "revoke-url", "", "Optional token revocation endpoint URL (HTTPS)")
	cmd.Flags().StringVar(&opts.userInfoURL, "user-info-url", "", "Optional userinfo endpoint URL (HTTPS)")
	cmd.Flags().IntVar(&opts.redirectPort, "redirect-port", 0, "Optional fixed loopback callback port (0 for ephemeral, or 1024-65535)")
	cmd.Flags().BoolVar(&opts.noPKCE, "no-pkce", false, "Disable PKCE S256 for providers that do not support it")
	return cmd
}

func newOAuthRemoveCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <id>",
		Short: "Remove a custom OAuth 2.0 provider or preset override",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			s, err := attachOAuthSettings(cmd.Context())
			if err != nil {
				return err
			}
			path, err := s.RemoveOAuthProvider(cmd.Context(), id)
			if err != nil {
				return oauthCommandError(err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), i18n.T("oauth.cli_removed", "provider", id, "path", path))
			return nil
		},
	}
}

func runOAuthLogin(cmd *cobra.Command, rawProvider string, scopes []string, noBrowser bool) error {
	provider := strings.TrimSpace(rawProvider)
	s, err := attachOAuthSettings(cmd.Context())
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
	defer stop()

	out := cmd.OutOrStdout()
	st, err := s.OAuthConnect(ctx, provider, scopes, func(authURL string) {
		if noBrowser || oauthIsHeadless() {
			fmt.Fprintln(out, i18n.T("oauth.cli_open_url", "provider", provider, "url", authURL))
			return
		}
		fmt.Fprintln(out, i18n.T("oauth.cli_opening_browser", "provider", provider, "url", authURL))
		oauthOpenBrowser(authURL)
	})
	if err != nil {
		return oauthCommandError(err)
	}
	id := cmp.Or(st.ID, provider)
	if st.Account != "" {
		fmt.Fprintln(out, "✓ "+i18n.T("oauth.cli_connected_account", "provider", id, "account", st.Account))
		return nil
	}
	fmt.Fprintln(out, "✓ "+i18n.T("oauth.cli_connected", "provider", id))
	return nil
}

func runOAuthAdd(cmd *cobra.Command, rawID string, opts oauthAddOptions) error {
	id := strings.TrimSpace(rawID)
	if !config.ValidOAuthProviderID(id) {
		return withCode(exitUsage, fmt.Errorf("invalid OAuth provider ID %q: must match ^[a-z0-9][a-z0-9_-]{0,31}$", id))
	}
	clientID := strings.TrimSpace(opts.clientID)
	if clientID == "" {
		return withCode(exitUsage, errors.New("--client-id is required"))
	}

	var clientSecret string
	if opts.clientSecretStdin {
		secret, err := readSecret(cmd, i18n.T("oauth.cli_secret_prompt", "provider", id))
		if err != nil {
			return err
		}
		clientSecret = secret
	}

	in := client.OAuthProviderConfigInput{
		ID:           id,
		DisplayName:  strings.TrimSpace(opts.displayName),
		AuthURL:      strings.TrimSpace(opts.authURL),
		TokenURL:     strings.TrimSpace(opts.tokenURL),
		RevokeURL:    strings.TrimSpace(opts.revokeURL),
		UserInfoURL:  strings.TrimSpace(opts.userInfoURL),
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Scopes:       opts.scopes,
		RedirectPort: opts.redirectPort,
	}
	if opts.noPKCE {
		pkce := false
		in.PKCE = &pkce
	}

	s, err := attachOAuthSettings(cmd.Context())
	if err != nil {
		return err
	}
	saved, path, err := s.SaveOAuthProvider(cmd.Context(), in)
	if err != nil {
		return oauthCommandError(err)
	}
	fmt.Fprintln(cmd.OutOrStdout(), "✓ "+i18n.T("oauth.cli_saved", "provider", cmp.Or(saved.ID, id), "path", path))
	return nil
}

func writeOAuthProvidersTable(out io.Writer, providers []client.OAuthProviderStatus) error {
	if len(providers) == 0 {
		fmt.Fprintln(out, i18n.T("oauth.cli_none"))
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
		i18n.T("oauth.cli_col_provider"),
		i18n.T("oauth.cli_col_type"),
		i18n.T("oauth.cli_col_status"),
		i18n.T("oauth.cli_col_account"),
		i18n.T("oauth.cli_col_scopes"),
		i18n.T("oauth.cli_col_plugins"),
	)
	for _, p := range providers {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			p.ID,
			oauthKindLabel(p),
			oauthStatusLabel(p),
			cmp.Or(p.Account, "-"),
			oauthScopesLabel(p),
			oauthPluginsLabel(p),
		)
	}
	return tw.Flush()
}

func oauthKindLabel(p client.OAuthProviderStatus) string {
	if p.IsCustom {
		return i18n.T("oauth.cli_kind_custom")
	}
	return i18n.T("oauth.cli_kind_preset")
}

func oauthStatusLabel(p client.OAuthProviderStatus) string {
	switch {
	case p.ReauthRequired:
		return i18n.T("oauth.cli_status_reauth_required")
	case p.Connected:
		return i18n.T("oauth.cli_status_connected")
	case !p.HasClientID && !p.Configured:
		return i18n.T("oauth.cli_status_needs_client_id")
	default:
		return i18n.T("oauth.cli_status_not_connected")
	}
}

func oauthScopesLabel(p client.OAuthProviderStatus) string {
	if len(p.GrantedScopes) > 0 {
		return strings.Join(p.GrantedScopes, ", ")
	}
	if len(p.Scopes) > 0 {
		return strings.Join(p.Scopes, ", ")
	}
	return "-"
}

func oauthPluginsLabel(p client.OAuthProviderStatus) string {
	if len(p.UsedByPlugins) == 0 {
		return "-"
	}
	return strings.Join(p.UsedByPlugins, ", ")
}

func isHeadlessBrowserEnv(goos string, getenv func(string) string) bool {
	if getenv("SSH_CONNECTION") != "" || getenv("SSH_TTY") != "" {
		return true
	}
	return goos == "linux" && getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == ""
}

func oauthCommandError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, oauth.ErrUnknownProvider) || errors.Is(err, oauth.ErrInvalidConfig) {
		return withCode(exitUsage, err)
	}
	return withCode(exitFailure, err)
}
