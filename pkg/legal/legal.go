// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package legal holds Blitz's license terms, embedded in every program:
// the MIT + NO CLAUDE License (MITNC-1.0), the NOTICE (Blitz's copyright
// and Code Puppy's MIT notice) and the notices of the third-party software
// the programs include. The CLI shows them with `blitz license` and
// /license, the service with `blitzd --license`, the desktop app in
// Settings › System › About.
//
// The texts are the repository's own LICENSE, NOTICE and
// THIRD_PARTY_NOTICES, copied in by Bazel when the package is built.
package legal

import (
	_ "embed"
	"strings"
)

// License is the MIT + NO CLAUDE License (MITNC-1.0), under which Blitz
// is released.
//
//go:embed LICENSE
var License string

// Notice is Blitz's NOTICE: its copyright, and the notices of the
// software it began from.
//
//go:embed NOTICE
var Notice string

// ThirdParty lists the third-party software the programs include, with
// each one's license (tools/third_party_notices.sh writes it).
//
//go:embed THIRD_PARTY_NOTICES
var ThirdParty string

// Summary is what `license` shows first: the NOTICE, then where the full
// texts are. command is how to ask for them: "blitz license" (then a
// space and full or third-party), or "blitzd --license=".
func Summary(command string) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(Notice))
	sep := " "
	if strings.HasSuffix(command, "=") {
		sep = ""
	}
	b.WriteString("\n\nThe full license:    " + command + sep + "full\n")
	b.WriteString("Third-party notices: " + command + sep + "third-party\n")
	return b.String()
}
