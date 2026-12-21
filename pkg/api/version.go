// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package api

import "regexp"

// release is a stamped release version: 0.6.2, or 0.6.2-3-gabc1234 a few
// commits on.
var release = regexp.MustCompile(`^\d+\.\d+\.\d+`)

// ShownVersion is a Blitz version as people see it: a release's with its
// "v" (v0.6.2), as the tags, the releases and the docs write it; anything
// else ("dev", a commit) as it is. The stamped version has no "v", since
// packages need it to start with a digit, and it's what the desktop app
// compares with the service's.
func ShownVersion(v string) string {
	if release.MatchString(v) {
		return "v" + v
	}
	return v
}
