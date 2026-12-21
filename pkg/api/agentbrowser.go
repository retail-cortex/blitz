// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package api

// AgentBrowserCommand is what a desktop window is asked to do with a view
// of the agent's browser (spec_050_agent_browser): open one, pass it a
// DevTools message, or close it.
type AgentBrowserCommand struct {
	// BrowserID names the view, the same in every command and reply.
	BrowserID string
	// Kind is "open", "message" or "close"; or, for a page the user asked
	// to see (AB-10), "page" (a web tab) or "external" (the system's
	// browser), with URL and no BrowserID; or "file", a workspace file to
	// open in the editor, with Path and Line (spec_060_blitz_tools DRV-31).
	Kind string
	// Message is a DevTools Protocol command as JSON (Kind "message").
	Message string
	// Show is "watch" (a tab the user sees) or "silent" (off screen), and
	// Profile the browser profile whose sign-ins it uses ("": none, a
	// throwaway session), for "open".
	Show    string
	Profile string
	// AllowLocal lets it reach loopback and private addresses, and
	// DenyDomains are never reached (web.deny_domains), for "open".
	AllowLocal  bool
	DenyDomains []string
	// PrivateSites are the profile's own sites, for "open": a name among
	// them may resolve to a private address (an intranet) without
	// AllowLocal; loopback still needs AllowLocal (BP-04a).
	PrivateSites []string
	// URL is the page to show, for "page" and "external".
	URL string
	// Path is the workspace file to open (relative to the workspace), and
	// Line the line to put the cursor on (0: the top), for "file".
	Path string
	Line int
}
