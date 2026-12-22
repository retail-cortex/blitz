// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package configtest configures Blitz for tests.
package configtest

import "github.com/retail-cortex/blitz/pkg/config"

// RunTools lets the agent's tools run without asking, with or without the
// OS sandbox. Bypass mode (auto_approve) needs the sandbox; where there's
// none (Ubuntu restricting unprivileged user namespaces, a container) the
// session falls back to asking, which no test answers, so allow rules for
// shell commands, writes and deletes cover it.
func RunTools(c *config.Config) {
	c.Blitz.AutoApprove = true
	c.Permissions.Allow = append(c.Permissions.Allow, "shell(*)", "write(**)", "delete(**)")
}
