// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/client"
	"github.com/retail-cortex/blitz/pkg/i18n"
	"github.com/spf13/cobra"
)

// pluginIndexSettingsClient is the narrow consumer-side interface for plugin
// index status/clear operations on pkg/client.Settings (Implements: PIDX-14).
type pluginIndexSettingsClient interface {
	GetPluginIndexStatus(ctx context.Context, name string) (*client.PluginIndexStatus, error)
	ClearPluginIndex(ctx context.Context, name string) (string, error)
}

// attachPluginIndexSettings connects to blitzd's ConfigService for plugin index
// operations (a seam for unit tests; Implements: PIDX-14).
var attachPluginIndexSettings = func(ctx context.Context) (pluginIndexSettingsClient, error) {
	sock, err := ensureService(ctx)
	if err != nil {
		return nil, err
	}
	return client.AttachSettings(sock), nil
}

// newPluginIndexCommand is `blitz plugin index status|clear <name>`
// (Implements: PIDX-14).
func newPluginIndexCommand(_ *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "index",
		Short: "Inspect or clear isolated search and graph indices for installed plugins",
		Long: `Inspect storage counts and quotas or purge the isolated URN-namespaced
search and knowledge graph index for an installed plugin.`,
	}

	var statusJSON bool
	statusCmd := &cobra.Command{
		Use:   "status <name>",
		Short: "Show isolated index counts, quotas, and state for a plugin",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPluginIndexStatus(cmd.Context(), args[0], statusJSON, cmd.OutOrStdout())
		},
	}
	statusCmd.Flags().BoolVar(&statusJSON, "json", false, "Print status as JSON")

	var clearJSON bool
	clearCmd := &cobra.Command{
		Use:   "clear <name>",
		Short: "Close open handles and purge the isolated index for a plugin",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPluginIndexClear(cmd.Context(), args[0], clearJSON, cmd.OutOrStdout())
		},
	}
	clearCmd.Flags().BoolVar(&clearJSON, "json", false, "Print result as JSON")

	cmd.AddCommand(statusCmd, clearCmd)
	return cmd
}

func runPluginIndexStatus(ctx context.Context, rawName string, asJSON bool, out io.Writer) error {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return withCode(exitUsage, errors.New("plugin name is required"))
	}
	s, err := attachPluginIndexSettings(ctx)
	if err != nil {
		return err
	}
	st, err := s.GetPluginIndexStatus(ctx, name)
	if err != nil {
		return mapPluginIndexErr(err)
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}
	printPluginIndexStatus(out, st)
	return nil
}

func runPluginIndexClear(ctx context.Context, rawName string, asJSON bool, out io.Writer) error {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return withCode(exitUsage, errors.New("plugin name is required"))
	}
	s, err := attachPluginIndexSettings(ctx)
	if err != nil {
		return err
	}
	ns, err := s.ClearPluginIndex(ctx, name)
	if err != nil {
		return mapPluginIndexErr(err)
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]string{
			"plugin":    name,
			"namespace": ns,
			"status":    "cleared",
		})
	}
	if ns != "" {
		fmt.Fprintln(out, i18n.T("plugin.index_cleared_ns", "name", name, "namespace", ns))
	} else {
		fmt.Fprintln(out, i18n.T("plugin.index_cleared", "name", name))
	}
	return nil
}

func printPluginIndexStatus(out io.Writer, st *client.PluginIndexStatus) {
	if st == nil {
		return
	}
	state := i18n.T("plugin.index_state_closed")
	if st.Open {
		state = i18n.T("plugin.index_state_open")
	}
	fmt.Fprintln(out, i18n.T("plugin.index_field_plugin", "value", st.Plugin))
	fmt.Fprintln(out, i18n.T("plugin.index_field_namespace", "value", st.Namespace))
	fmt.Fprintln(out, i18n.T("plugin.index_field_state", "value", state))
	if st.Dir != "" {
		fmt.Fprintln(out, i18n.T("plugin.index_field_dir", "value", st.Dir))
	}
	fmt.Fprintln(out, i18n.T("plugin.index_field_docs", "count", st.Docs, "max", st.Quotas.MaxDocs))
	fmt.Fprintln(out, i18n.T("plugin.index_field_nodes", "count", st.Nodes, "max", st.Quotas.MaxNodes))
	fmt.Fprintln(out, i18n.T("plugin.index_field_edges", "count", st.Edges, "max", st.Quotas.MaxEdges))
	fmt.Fprintln(out, i18n.T("plugin.index_field_communities", "count", st.Communities))
}

func mapPluginIndexErr(err error) error {
	if errors.Is(err, api.ErrPluginNotFound) {
		return withCode(exitUsage, err)
	}
	return err
}
