// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/retail-cortex/blitz/apps/cli/internal/tui"
	"github.com/retail-cortex/blitz/pkg/client"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/i18n"
	"github.com/retail-cortex/blitz/pkg/modelfacts"
	"github.com/spf13/cobra"
)

// newModelsCommand is `blitz models [provider…]`: the models each
// configured provider offers, from its API, with the prices Blitz knows
// (spec_027_parity PAR-MOD-03).
func newModelsCommand(g *globalFlags) *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "models [provider…]",
		Short: "List the models your providers offer, with the prices Blitz knows",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig(g)
			if err != nil {
				return err
			}
			sock, err := ensureService(cmd.Context())
			if err != nil {
				return err
			}
			dir, err := filepath.Abs(config.ExpandHome(cfg.Tools.WorkspaceDir))
			if err != nil {
				return err
			}
			settings := client.AttachSettings(sock)
			list, err := settings.ListChatModels(cmd.Context(), dir, args...)
			if all {
				list, err = settings.ListModels(cmd.Context(), dir, args...)
			}
			if err != nil {
				return err
			}
			if len(args) == 0 && len(list) == 0 {
				return withCode(exitUsage, fmt.Errorf("no provider is set up: give one a key with blitz config set-key <provider>, or sign in with blitz auth login; or name one (gemini, anthropic, openai, ollama)"))
			}
			out := cmd.OutOrStdout()
			failed := 0
			for _, pm := range list {
				fmt.Fprintf(out, "%s\n", pm.Provider)
				if pm.Err != "" {
					failed++
					fmt.Fprintf(out, "%s\n\n", i18n.T("model.cli_list_failed", "error", pm.Err))
					continue
				}
				if pm.Note != "" {
					fmt.Fprintf(out, "  (%s)\n", pm.Note)
				}
				var buf bytes.Buffer
				tw := tabwriter.NewWriter(&buf, 2, 4, 2, ' ', 0)
				now := time.Now()
				colors := make([]string, len(pm.Models))
				for i, m := range pm.Models {
					price := "-"
					if m.HasPrice {
						price = i18n.T("model.cli_price", "input", fmt.Sprintf("$%.2f", m.InputPerMTok), "output", fmt.Sprintf("$%.2f", m.OutputPerMTok))
					}
					line := fmt.Sprintf("  %s/%s\t%s", pm.Provider, m.ID, price)
					if about := modelAboutAt(m, now); about != "" {
						line += "\t" + about
					}
					colors[i] = deprecationANSI(m.DeprecationDate, now)
					fmt.Fprintln(tw, line)
				}
				tw.Flush()
				if len(pm.Models) > 0 {
					for i, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
						if i < len(colors) && colors[i] != "" {
							fmt.Fprintf(out, "%s%s%s\n", colors[i], line, tui.Reset)
						} else {
							fmt.Fprintln(out, line)
						}
					}
				}
				fmt.Fprintln(out)
			}
			if failed > 0 {
				return withCode(exitFailure, fmt.Errorf("%d provider(s) couldn't list their models", failed))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Everything the providers list, not only the models that hold a conversation")
	cmd.AddCommand(newModelsForgetCommand())
	return cmd
}

// newModelsForgetCommand is `blitz models forget <model>`: clears what
// Blitz learned about a model from its refusals (spec_056 CA-14), so the
// model is asked again; <model> is provider/model, or a model's name under
// any provider. The service reads the change at its next call.
func newModelsForgetCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "forget <model>",
		Short: "Forget what Blitz learned about a model from its refusals",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			gone, err := modelfacts.Open(modelfacts.Path(config.Dir())).Forget(args[0])
			if err != nil {
				return err
			}
			if len(gone) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), i18n.T("model.cli_forgot_none", "model", args[0]))
				return nil
			}
			fmt.Fprintln(cmd.OutOrStdout(), i18n.T("model.cli_forgot", "models", strings.Join(gone, ", ")))
			return nil
		},
	}
}

// modelAbout is what the organization says of one of its models (EN-21):
// its name, whether it's the default, what it can do, and any deprecation date.
func modelAbout(m client.ListedModel) string {
	return modelAboutAt(m, time.Now())
}

func modelAboutAt(m client.ListedModel, now time.Time) string {
	var parts []string
	if m.DisplayName != "" && m.DisplayName != m.ID {
		parts = append(parts, m.DisplayName)
	}
	if m.Default {
		parts = append(parts, i18n.T("model.cli_default"))
	}
	if c := m.Caps; c != nil {
		var can []string
		for _, f := range []struct {
			on   bool
			what string
		}{{c.Tools, i18n.T("model.cli_tools")}, {c.Images, i18n.T("model.cli_images")}, {c.Thinking, i18n.T("model.cli_thinking")}} {
			if f.on {
				can = append(can, f.what)
			}
		}
		if c.Context > 0 {
			can = append(can, i18n.T("model.cli_context", "size", c.Context/1000))
		}
		if len(can) > 0 {
			parts = append(parts, strings.Join(can, ", "))
		}
	}
	if notice := deprecationNotice(m.DeprecationDate, m.ReplacementModel, now); notice != "" {
		parts = append(parts, notice)
	}
	return strings.Join(parts, " · ")
}

func deprecationNotice(date, replacement string, now time.Time) string {
	date = strings.TrimSpace(date)
	if date == "" {
		return ""
	}
	label := "deprecated " + date
	if config.IsRetired(date, now) {
		label = "retired " + date
	}
	if replacement != "" {
		label += " -> " + replacement
	}
	return label
}

func deprecationANSI(date string, now time.Time) string {
	switch config.DeprecationSeverity(date, now) {
	case config.DeprecationWarn:
		return tui.Yellow
	case config.DeprecationDanger:
		return tui.Red
	default:
		return ""
	}
}
