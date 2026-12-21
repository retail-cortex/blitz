// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"github.com/retail-cortex/blitz/apps/cli/internal/tui"
	"github.com/spf13/cobra"
)

// newLicenseCommand is `blitz license [full|third-party]`: the NOTICE,
// the MITNC-1.0 license, or the third-party notices, as /license shows them.
func newLicenseCommand() *cobra.Command {
	return &cobra.Command{
		Use:       "license [full|third-party]",
		Short:     "Show Blitz's license and the third-party notices",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: []string{"full", "third-party"},
		RunE: func(cmd *cobra.Command, args []string) error {
			which := ""
			if len(args) == 1 {
				which = args[0]
			}
			text, err := tui.LicenseText(which, "blitz license")
			if err != nil {
				return withCode(exitUsage, err)
			}
			return tui.Page(cmd.OutOrStdout(), text)
		},
	}
}
