// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tui

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/retail-cortex/blitz/pkg/legal"
	"golang.org/x/term"
)

// LicenseText is what `license` shows for which: "" (the NOTICE and where
// to find the rest), "full" (the MITNC-1.0 license) or "third-party" (the
// notices of the software Blitz includes). command is how the caller is
// invoked, for the pointers in the summary.
func LicenseText(which, command string) (string, error) {
	switch which {
	case "":
		return legal.Summary(command), nil
	case "full":
		return legal.License, nil
	case "third-party", "third_party", "thirdparty":
		return legal.ThirdParty, nil
	}
	return "", fmt.Errorf("unknown license text %q: use full or third-party", which)
}

// Page writes text to out, through $PAGER (else less) when out is a
// terminal and the text is taller than it.
func Page(out io.Writer, text string) error {
	f, ok := out.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		_, err := io.WriteString(out, text)
		return err
	}
	_, rows, err := term.GetSize(int(f.Fd()))
	if err != nil || strings.Count(text, "\n") < rows-1 {
		_, err := io.WriteString(out, text)
		return err
	}
	pager := os.Getenv("PAGER")
	if pager == "" {
		pager = "less"
	}
	cmd := exec.Command("sh", "-c", pager)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(text), f, os.Stderr
	if err := cmd.Run(); err != nil {
		// No pager: print it.
		_, err := io.WriteString(out, text)
		return err
	}
	return nil
}
