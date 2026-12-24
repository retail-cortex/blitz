// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprise

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
)

// CatalogFile is one of the catalog's files for this person: what it is
// (an agent, rule, skill or skill's file, guardrail, command, MCP server
// or connector), its name, its path in the catalog, how it applies
// (locked or default) and its contents' SHA-256.
type CatalogFile struct {
	Kind   string   `json:"kind"`
	Name   string   `json:"name"`
	Path   string   `json:"path"`
	Lock   string   `json:"lock"`
	Groups []string `json:"groups,omitempty"`
	SHA256 string   `json:"sha256"`
	Size   int      `json:"size"`
}

// Policy is the organization's policy (spec_053_enterprise EN-35), as far
// as Blitz applies it: how often to fetch the catalog, and the rules
// pkg/config applies from policy.json, one type for both so neither
// drops what the other reads.
type Policy struct {
	// Refresh is how often to fetch the catalog when its stream isn't up,
	// as a Go duration ("15m" when unset).
	Refresh string `json:"refresh"`
	config.OrgPolicy
}

// Manifest is a version of the catalog for this person.
type Manifest struct {
	Version int           `json:"version"`
	Commit  string        `json:"commit"`
	Built   time.Time     `json:"built"`
	Files   []CatalogFile `json:"files"`
	Policy  Policy        `json:"policy"`
	// Expires is when Blitz stops working under it unrenewed (EN-33).
	Expires time.Time `json:"expires"`
}

// The catalog's files in the organization's folder (EN-33, EN-54).
const (
	catalogFile  = "catalog.json" // the signed manifest, as the service sent it
	catalogETag  = "catalog.etag"
	filesDir     = "files"   // the files by SHA-256
	layersDir    = "catalog" // default/ and locked/, laid out as .agents
	PolicyFile   = "policy.json"
	defaultLayer = "default"
	lockedLayer  = "locked"
)

// LoadCatalog is the manifest kept in dir, checked again against the keys
// kept with it; nil when there's none or it doesn't check.
func LoadCatalog(dir string) *Manifest {
	data, err := os.ReadFile(filepath.Join(dir, catalogFile))
	if err != nil {
		return nil
	}
	var keys map[string]string
	if raw, err := os.ReadFile(filepath.Join(dir, keysFile)); err != nil || json.Unmarshal(raw, &keys) != nil {
		return nil
	}
	var m Manifest
	if openSigned(data, keys, &m) != nil {
		return nil
	}
	return &m
}

// LayerDirs are the catalog's layers in dir: its default items, which a
// workspace or the person may override, and its locked ones, which apply
// over theirs (EN-31). Both are laid out as a workspace's .agents folder.
func LayerDirs(dir string) (defaults, locked string) {
	return filepath.Join(dir, layersDir, defaultLayer), filepath.Join(dir, layersDir, lockedLayer)
}

// safePath is p as a path inside a layer, or false for one that would
// leave it.
func safePath(p string) (string, bool) {
	clean := path.Clean(p)
	if clean == "." || path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return filepath.FromSlash(clean), true
}

func refusalFromBody(status int, data []byte) *Refusal {
	var r struct{ Code, Message string }
	_ = json.Unmarshal(data, &r)
	return &Refusal{Status: status, Code: r.Code, Message: r.Message}
}

func (c *Client) refuseStatus(status int, data []byte) *Refusal {
	if status == http.StatusUnauthorized {
		c.Invalidate()
	}
	return refusalFromBody(status, data)
}

func (c *Client) fetchCatalog(ctx context.Context, token, dir string) (int, string, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"/api/v1/catalog", nil)
	if err != nil {
		return 0, "", nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	// Not near its expiry, as for the policy (EN-33d).
	if tag, err := os.ReadFile(filepath.Join(dir, catalogETag)); err == nil {
		if kept := LoadCatalog(dir); kept != nil && !c.expiresSoon(kept.Expires) {
			req.Header.Set("If-None-Match", string(tag))
		}
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return 0, "", nil, fmt.Errorf("reaching the organization's service: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return 0, "", nil, err
	}
	return res.StatusCode, res.Header.Get("ETag"), data, nil
}

func handleCatalogNotFound(dir string, data []byte) (*Manifest, bool, error) {
	// "None published", but unsigned: a proxy or a misrouted deploy
	// says the same. The kept catalog and its policy stay; only a
	// signed manifest changes them (EN-33), an empty one to none.
	kept := LoadCatalog(dir)
	ref := refusalFromBody(http.StatusNotFound, data)
	if ref.Code == CatalogRemoved && policyTookOver(dir) {
		// The service retired its catalog (its policy comes from
		// /api/v1/policy, EN-38): one kept from before goes, quietly.
		// Unsigned, so only once a signed policy from the policy API
		// is kept: before that, anyone on the way could say it and
		// drop the locked servers and connectors (EN-33a).
		return nil, kept != nil, dropCatalog(dir, kept != nil)
	}
	if kept == nil {
		return nil, false, nil
	}
	return kept, false, ref
}

func catalogPersistFiles(dir string, m Manifest, keys map[string]string, data []byte, etag string) ([]namedData, error) {
	rawKeys, err := json.Marshal(keys)
	if err != nil {
		return nil, fmt.Errorf("encoding catalog keys: %w", err)
	}
	files := []namedData{{keysFile, rawKeys}, {catalogFile, data}, {catalogETag, []byte(etag)}}
	// What the settings read as they load: the policy and the expiry, from
	// the manifest while the service doesn't serve one of its own; once it
	// does, its (with why) stands (EN-38).
	if _, err := os.Stat(filepath.Join(dir, policyETag)); err != nil {
		policy, err := json.Marshal(struct {
			Policy  Policy    `json:"policy"`
			Expires time.Time `json:"expires"`
		}{m.Policy, m.Expires})
		if err != nil {
			return nil, fmt.Errorf("encoding catalog policy: %w", err)
		}
		files = append(files, namedData{PolicyFile, policy})
	}
	return files, nil
}

func (c *Client) applyCatalog(ctx context.Context, token, dir, etag string, data []byte) (*Manifest, bool, error) {
	var m Manifest
	keys, err := c.openSignedWithKeys(ctx, data, &m)
	if err != nil {
		return LoadCatalog(dir), false, err
	}
	if err := c.fetchFiles(ctx, token, dir, m.Files); err != nil {
		return LoadCatalog(dir), false, err
	}
	if err := layOut(dir, m); err != nil {
		return LoadCatalog(dir), false, err
	}
	files, err := catalogPersistFiles(dir, m, keys, data, etag)
	if err != nil {
		return LoadCatalog(dir), false, err
	}
	if err := writeFiles(dir, files); err != nil {
		return &m, true, err
	}
	return &m, true, nil
}

// RefreshCatalog asks the service for the person's catalog (with the ETag
// of the one kept), checks its signature and each file's SHA-256, and
// lays it out in dir: the default and locked layers, built beside the
// old ones and swapped in whole, and the policy. It returns the catalog
// in dir after, and whether it changed; nil when the service has none.
// A catalog that doesn't check is refused and the last one kept, as it
// is when the service answers 404 (unsigned) with one kept.
func (c *Client) RefreshCatalog(ctx context.Context, dir string) (*Manifest, bool, error) {
	token, err := c.AccessToken(ctx)
	if err != nil {
		return LoadCatalog(dir), false, err
	}
	status, etag, data, err := c.fetchCatalog(ctx, token, dir)
	if err != nil {
		return LoadCatalog(dir), false, err
	}
	switch status {
	case http.StatusNotModified:
		return LoadCatalog(dir), false, nil
	case http.StatusNotFound:
		return handleCatalogNotFound(dir, data)
	case http.StatusOK:
		return c.applyCatalog(ctx, token, dir, etag, data)
	default:
		return LoadCatalog(dir), false, c.refuseStatus(status, data)
	}
}

func (c *Client) fetchCatalogFile(ctx context.Context, token, store string, f CatalogFile) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"/api/v1/catalog/files/"+f.SHA256, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("reaching the organization's service: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	res.Body.Close()
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		err := &Refusal{Status: res.StatusCode, Message: fmt.Sprintf("the organization's catalog file %s: %s", f.Path, res.Status)}
		c.refused(err)
		return err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != f.SHA256 {
		return fmt.Errorf("%w: %s doesn't match its hash", ErrSignature, f.Path)
	}
	return writeFile(store, f.SHA256, data)
}

func pruneCatalogFiles(store string, want map[string]bool) error {
	entries, err := os.ReadDir(store)
	if err != nil {
		return fmt.Errorf("listing catalog files: %w", err)
	}
	for _, e := range entries {
		if !want[e.Name()] {
			_ = os.Remove(filepath.Join(store, e.Name()))
		}
	}
	return nil
}

// fetchFiles fetches the files dir hasn't kept, checking each one's
// SHA-256, and drops the kept ones the catalog no longer has.
func (c *Client) fetchFiles(ctx context.Context, token, dir string, files []CatalogFile) error {
	store := filepath.Join(dir, filesDir)
	if err := os.MkdirAll(store, 0o700); err != nil {
		return err
	}
	want := map[string]bool{}
	for _, f := range files {
		want[f.SHA256] = true
		if _, err := os.Stat(filepath.Join(store, f.SHA256)); err == nil {
			continue
		}
		if err := c.fetchCatalogFile(ctx, token, store, f); err != nil {
			return err
		}
	}
	return pruneCatalogFiles(store, want)
}

// layOut builds the layers for m from the kept files beside the old ones,
// then swaps them in.
// CatalogRemoved is the code a service whose catalog is retired answers
// /api/v1/catalog with.
const CatalogRemoved = "catalog_removed"

// dropCatalog removes a catalog kept from before (kept), its files laid
// out, the manifest and its tag.
func dropCatalog(dir string, kept bool) error {
	if !kept {
		return nil
	}
	if err := layOut(dir, Manifest{}); err != nil {
		return err
	}
	for _, f := range []string{catalogFile, catalogETag} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func layOut(dir string, m Manifest) error {
	next := filepath.Join(dir, layersDir+".next")
	if err := os.RemoveAll(next); err != nil {
		return err
	}
	for _, f := range m.Files {
		p, ok := safePath(f.Path)
		if !ok {
			return fmt.Errorf("the organization's catalog names a file outside it: %s", f.Path)
		}
		layer := defaultLayer
		if f.Lock == "locked" {
			layer = lockedLayer
		}
		data, err := os.ReadFile(filepath.Join(dir, filesDir, f.SHA256))
		if err != nil {
			return err
		}
		to := filepath.Join(next, layer, p)
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(to, data, 0o600); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(next, 0o700); err != nil {
		return err
	}
	old := filepath.Join(dir, layersDir+".old")
	_ = os.RemoveAll(old)
	cur := filepath.Join(dir, layersDir)
	if _, err := os.Stat(cur); err == nil {
		if err := os.Rename(cur, old); err != nil {
			return err
		}
	}
	if err := os.Rename(next, cur); err != nil {
		return err
	}
	return os.RemoveAll(old)
}

// WatchCatalog follows the service's stream of catalog versions, calling
// on for each one published, until ctx ends or the stream does (the
// error says why).
func (c *Client) WatchCatalog(ctx context.Context, on func()) error {
	token, err := c.AccessToken(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"/api/v1/catalog/watch", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")
	res, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("reaching the organization's service: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		err := &Refusal{Status: res.StatusCode}
		c.refused(err)
		return err
	}
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "event: catalog") {
			on()
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return errors.New("the organization's service ended the catalog's stream")
}
