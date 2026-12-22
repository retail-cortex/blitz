// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/retail-cortex/blitz/pkg/client"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/i18n"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/spf13/cobra"
)

// scratchExtensions are common typed scratch extensions offered by shell
// completion for `blitz scratch new <ext>` (Implements: SCR-01, §5.2).
var scratchExtensions = []string{
	"go", "json", "yaml", "toml", "md", "sql", "sh", "ts", "tsx",
	"js", "jsx", "py", "rs", "txt", "html", "css", "xml", "http",
	"proto", "csv",
}

// newScratchCommand is `blitz scratch list|new|path`: persistent typed scratch
// files scoped to the active workspace or global (~/.blitz/scratches/) over
// ScratchService (.agents/specs/020-scratch-pad.md; Implements: SCR-01, SCR-02, SCR-03, §5.2).
func newScratchCommand(g *globalFlags) *cobra.Command {
	var global bool
	cmd := &cobra.Command{
		Use:   "scratch",
		Short: "Create, list, and locate persistent workspace or global scratch files",
		Example: `  blitz scratch list
  blitz scratch list --global
  blitz scratch new go
  blitz scratch new sql --global --edit
  blitz scratch path scratch.go`,
	}
	cmd.PersistentFlags().BoolVar(&global, "global", false, "Operate on global scratches (~/.blitz/scratches/) instead of the workspace's")

	cmd.AddCommand(
		newScratchListCommand(g, &global),
		newScratchNewCommand(g, &global),
		newScratchPathCommand(g, &global),
	)
	return cmd
}

// newScratchListCommand implements `blitz scratch list [--global] [-d <dir>]`
// (Implements: SCR-01, SCR-02, §5.2).
func newScratchListCommand(g *globalFlags, global *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List scratch files in the workspace (or global with --global)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			scope, ws, err := resolveScratchScope(g, *global)
			if err != nil {
				return err
			}
			sc, cleanup, err := attachScratchClient(cmd.Context(), g)
			if err != nil {
				return err
			}
			defer cleanup()

			entries, err := sc.ListScratches(cmd.Context(), scope, ws)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(entries) == 0 {
				fmt.Fprintln(out, i18n.T("scratch.cli_none"))
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			for _, e := range entries {
				updated := "-"
				if ts := e.GetUpdatedAt(); ts != nil {
					updated = ts.AsTime().Local().Format(time.DateTime)
				}
				lang := cmp.Or(e.GetLanguageId(), e.GetExtension(), "-")
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.GetRef().GetName(), lang, formatScratchSize(e.GetSizeBytes()), updated)
			}
			return tw.Flush()
		},
	}
}

// newScratchNewCommand implements `blitz scratch new <ext> [--global] [--edit] [-d <dir>]`
// (Implements: SCR-01, SCR-02, SCR-03, §5.2).
func newScratchNewCommand(g *globalFlags, global *bool) *cobra.Command {
	var edit bool
	cmd := &cobra.Command{
		Use:   "new <ext>",
		Short: "Create the next auto-numbered scratch file for <ext>",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			scope, ws, err := resolveScratchScope(g, *global)
			if err != nil {
				return err
			}
			sc, cleanup, err := attachScratchClient(cmd.Context(), g)
			if err != nil {
				return err
			}
			defer cleanup()

			entry, err := sc.CreateScratch(cmd.Context(), scope, ws, args[0], nil, false, false)
			if err != nil {
				return err
			}
			if edit {
				if err := launchScratchEditor(cmd, entry.GetPath()); err != nil {
					return err
				}
			}
			fmt.Fprintln(cmd.OutOrStdout(), entry.GetPath())
			return nil
		},
	}
	cmd.Flags().BoolVar(&edit, "edit", false, "Open the new scratch file in $VISUAL, $EDITOR, or vi")
	return cmd
}

// newScratchPathCommand implements `blitz scratch path <name> [--global] [-d <dir>]`
// (Implements: SCR-01, SCR-02, §5.2).
func newScratchPathCommand(g *globalFlags, global *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "path <name>",
		Short: "Print the on-disk path of an existing scratch file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			scope, ws, err := resolveScratchScope(g, *global)
			if err != nil {
				return err
			}
			sc, cleanup, err := attachScratchClient(cmd.Context(), g)
			if err != nil {
				return err
			}
			defer cleanup()

			ref := &pb.ScratchRef{
				Scope:       scope,
				WorkspaceId: ws,
				Name:        args[0],
			}
			entry, _, err := sc.ReadScratch(cmd.Context(), ref)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), entry.GetPath())
			return nil
		},
	}
}

// resolveScratchScope maps --global and -d/$PWD to the ScratchService scope
// and workspace ID, rejecting invalid directories cleanly (Implements: SCR-01, SCR-02).
func resolveScratchScope(g *globalFlags, global bool) (pb.ScratchScope, string, error) {
	if global {
		return pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, "", nil
	}
	ws, err := workspaceDir(g)
	if err != nil {
		return pb.ScratchScope_SCRATCH_SCOPE_UNSPECIFIED, "", withCode(exitUsage, fmt.Errorf("cannot resolve workspace directory: %w", err))
	}
	info, err := os.Stat(ws)
	if err != nil || !info.IsDir() {
		return pb.ScratchScope_SCRATCH_SCOPE_UNSPECIFIED, "", withCode(exitUsage, fmt.Errorf("workspace directory %q is not a valid directory (pass --global for global scratches)", ws))
	}
	if config.IsScratchWorkspace(g.config, ws) {
		return pb.ScratchScope_SCRATCH_SCOPE_UNSPECIFIED, "", withCode(exitUsage, errors.New("internal scratch-workspace cannot host workspace scratches (pass --global for global scratches)"))
	}
	return pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, ws, nil
}

// attachScratchClient connects to blitzd's ScratchService (starting blitzd on
// demand, or a private instance when --config overrides the config dir).
func attachScratchClient(ctx context.Context, g *globalFlags) (*client.ScratchClient, func(), error) {
	if g.config != "" {
		sock, err := startPrivate(ctx, serviceOptions{Config: g.config})
		if err != nil {
			return nil, nil, err
		}
		return client.AttachScratch(sock), func() { stopPrivateAt(sock) }, nil
	}
	sock, err := ensureService(ctx)
	if err != nil {
		return nil, nil, err
	}
	return client.AttachScratch(sock), func() {}, nil
}

func resolveScratchEditor() string {
	if v := strings.TrimSpace(os.Getenv("VISUAL")); v != "" {
		return v
	}
	if e := strings.TrimSpace(os.Getenv("EDITOR")); e != "" {
		return e
	}
	return "vi"
}

func launchScratchEditor(cmd *cobra.Command, path string) error {
	editor := resolveScratchEditor()
	c := exec.Command("/bin/sh", "-c", editor+` "$1"`, "sh", path)
	c.Stdin, c.Stdout, c.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	return c.Run()
}

func formatScratchSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}
