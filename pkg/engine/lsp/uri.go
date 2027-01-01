// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package lsp

import (
	"net/url"
	"path"
	"strings"

	"github.com/retail-cortex/blitz/pkg/wsl"
)

// uriMapper translates file paths to and from LSP file:// URIs, mapping
// Windows host paths to Linux WSL URIs (and vice versa) when a language server
// runs inside WSL (Implements: ENV-02, ENV-04).
type uriMapper struct {
	wsl    bool
	distro string
}

// newURIMapper builds a uriMapper for a language server configured with
// serverWSL running against project root. WSL mode activates when serverWSL
// is non-empty ("true", "default", or a valid distro name) or when root is a
// WSL UNC path (\\wsl.localhost\<distro>\... or \\wsl$\<distro>\...).
func newURIMapper(serverWSL, root string) uriMapper {
	_, dirDistro, isUNC := wsl.ToWSLPath(root)
	if !isUNC {
		dirDistro = ""
	}
	spec := strings.TrimSpace(serverWSL)
	if spec == "" {
		if dirDistro != "" {
			return uriMapper{wsl: true, distro: dirDistro}
		}
		return uriMapper{}
	}
	if strings.EqualFold(spec, "true") || strings.EqualFold(spec, "default") {
		return uriMapper{wsl: true, distro: dirDistro}
	}
	if wsl.ValidDistro(spec) {
		return uriMapper{wsl: true, distro: spec}
	}
	if dirDistro != "" {
		return uriMapper{wsl: true, distro: dirDistro}
	}
	return uriMapper{}
}

// ToURI converts a host filesystem path to a file:// URI understood by the
// language server. In WSL mode, Windows drive and WSL UNC paths are mapped to
// their Linux WSL equivalents (/mnt/<drive>/... or /home/...); paths that
// cannot be translated fall back to fileURI.
func (m uriMapper) ToURI(hostPath string) string {
	if !m.wsl {
		return fileURI(hostPath)
	}
	wslPath, _, ok := wsl.ToWSLPath(hostPath)
	if !ok {
		return fileURI(hostPath)
	}
	if !strings.HasPrefix(wslPath, "/") {
		wslPath = "/" + wslPath
	}
	return (&url.URL{Scheme: "file", Path: wslPath}).String()
}

// FromURI converts an incoming LSP file:// URI into a host filesystem path.
// In WSL mode, /mnt/<drive>/... URIs map to Windows drive paths and native
// Linux paths map to \\wsl.localhost\<distro>\... when a distro is known.
func (m uriMapper) FromURI(uri string) string {
	if !m.wsl {
		return uriPath(uri)
	}
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return uri
	}
	return wsl.FromWSLPath(u.Path, m.distro)
}

// NormalURI canonicalizes a file:// URI in the server's URI namespace.
func (m uriMapper) NormalURI(uri string) string {
	if !m.wsl {
		return normalURI(uri)
	}
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return uri
	}
	hostPath := wsl.FromWSLPath(u.Path, m.distro)
	if hostPath != u.Path {
		return m.ToURI(hostPath)
	}
	cleaned := path.Clean(u.Path)
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	return (&url.URL{Scheme: "file", Path: cleaned}).String()
}
