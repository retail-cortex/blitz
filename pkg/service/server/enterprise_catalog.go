// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/enterprise"
)

// startCatalog keeps the organization's catalog current for c while it's
// the connection (spec_053_enterprise EN-32): fetched once signed in,
// again on each version its service's stream announces, and on the
// policy's refresh while the stream is down; open workspaces load each
// change. Called with s.ent.mu held.
func (s *Server) startCatalog(c *enterprise.Client) {
	ctx, cancel := context.WithCancel(context.Background())
	kick := make(chan struct{}, 1)
	s.ent.kick = kick
	retry := cmp.Or(s.ent.retry, 30*time.Second)
	idle := cmp.Or(s.ent.idle, time.Minute)
	dir := s.brandingDir(c)
	syncKick := make(chan struct{}, 1)
	s.ent.syncs.kick = syncKick
	s.ent.wgMu.Lock()
	s.ent.stopped = false
	s.ent.bgCtx = ctx
	s.ent.stop = cancel
	s.ent.wg.Go("enterprise-syncs", func() { s.runSyncs(ctx, c, syncKick) })
	s.ent.wg.Go("enterprise-catalog", func() { s.watchCatalogLoop(ctx, c, dir, kick, retry, idle) })
	s.ent.wgMu.Unlock()
}

func waitCatalog(ctx context.Context, kick <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-kick:
	case <-t.C:
	}
	return true
}

func (s *Server) catalogRefreshInterval(ctx context.Context, c *enterprise.Client, dir string, retry time.Duration) time.Duration {
	m, _, _ := s.refreshOrg(ctx, c, dir)
	// Without a catalog there's no policy, and the organization's
	// models wait for one: asked for again soon.
	if m == nil {
		return retry
	}
	if d, err := time.ParseDuration(m.Policy.Refresh); err == nil && d > 0 {
		return d
	}
	return 15 * time.Minute
}

func (s *Server) watchCatalogOnce(ctx context.Context, c *enterprise.Client, dir string, retry, every time.Duration) error {
	// Each version the stream announces is fetched as it comes,
	// and the policy's refresh fetches again even while it's up:
	// a stream that stays open but says nothing (to a replica on
	// its way out, say) never keeps Blitz on what it has. One
	// that ends or can't start is tried again later. Cancel (not
	// a deadline) when every elapses so reach.RoundTrip doesn't
	// mistake a scheduled refresh (short in tests) for a down
	// server (EN-37).
	wctx, stop := context.WithCancel(ctx)
	var due atomic.Bool
	timer := time.AfterFunc(every, func() {
		due.Store(true)
		stop()
	})
	err := c.WatchCatalog(wctx, func() { s.catalogRefreshInterval(ctx, c, dir, retry) })
	timer.Stop()
	stop()
	if err != nil && !due.Load() {
		return err
	}
	return nil
}

func (s *Server) watchCatalogLoop(ctx context.Context, c *enterprise.Client, dir string, kick <-chan struct{}, retry, idle time.Duration) {
	for ctx.Err() == nil {
		if !c.Status().SignedIn {
			if !waitCatalog(ctx, kick, idle) {
				return
			}
			continue
		}
		every := s.catalogRefreshInterval(ctx, c, dir, retry)
		if err := s.watchCatalogOnce(ctx, c, dir, retry, every); err != nil && ctx.Err() == nil {
			if !waitCatalog(ctx, kick, min(retry, every)) {
				return
			}
		}
	}
}

// refreshOrg fetches the organization's catalog and the person's own
// policy into dir (EN-32, EN-38), one fetch at a time, and tells the open
// workspaces when either changed. Its error is the catalog's or the
// policy's, logged too.
func (s *Server) refreshOrg(ctx context.Context, c *enterprise.Client, dir string) (*enterprise.Manifest, bool, error) {
	s.ent.refreshMu.Lock()
	defer s.ent.refreshMu.Unlock()
	m, changed, catErr := c.RefreshCatalog(ctx, dir)
	if catErr != nil && ctx.Err() == nil {
		slog.Warn("the organization's catalog", "error", catErr)
	}
	// The person's own policy, with why each setting is what it is and
	// their rules and guardrails (EN-38), from a service that serves one;
	// the catalog's stands from one that doesn't.
	polChanged, polErr := c.RefreshPolicy(ctx, dir)
	if errors.Is(polErr, enterprise.ErrNoPolicyAPI) {
		polErr = nil
	}
	if polErr != nil && ctx.Err() == nil {
		slog.Warn("the organization's policy", "error", polErr)
	}
	changed = changed || polChanged
	if changed {
		configService{s}.changed(ctx, "", "")
	}
	if polErr == nil && c.Status().SignedIn {
		s.schedulePersonalSync(ctx, c, dir)
	}
	return m, changed, errors.Join(catErr, polErr)
}

func (s *Server) schedulePersonalSync(ctx context.Context, c *enterprise.Client, dir string) {
	s.ent.wgMu.Lock()
	defer s.ent.wgMu.Unlock()
	if s.ent.stopped {
		return
	}
	pctx := s.ent.bgCtx
	if pctx == nil {
		pctx = context.WithoutCancel(ctx)
	}
	s.ent.wg.Go("enterprise-sync-personal", func() { s.syncPersonal(pctx, c, dir) })
}

// syncPersonal syncs the person's own assets under ~/.blitz with the
// organization's service (spec_053 EN-93), one sync at a time, and tells
// the open workspaces when it brought any in.
func (s *Server) syncPersonal(ctx context.Context, c *enterprise.Client, dir string) {
	if !s.ent.personalMu.TryLock() {
		return // one is going: it reads the same
	}
	defer s.ent.personalMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	rep, err := enterprise.SyncPersonal(ctx, c, config.ConfigDir(s.configDir), filepath.Join(dir, "personal.json"))
	if err != nil && !errors.Is(err, enterprise.ErrNoPolicyAPI) && ctx.Err() == nil {
		if ref, ok := errors.AsType[*enterprise.Refusal](err); !ok || ref.Status != http.StatusNotFound {
			slog.Warn("syncing your own agents, skills and workflows with your organization", "error", err)
		}
	}
	if len(rep.Sent)+len(rep.Received)+len(rep.Removed)+len(rep.Conflicts) > 0 {
		slog.Info("your own agents, skills and workflows synced with your organization", "sent", rep.Sent, "received", rep.Received, "removed", rep.Removed, "conflicts", rep.Conflicts)
	}
	if len(rep.Received)+len(rep.Removed) > 0 {
		configService{s}.changed(ctx, "", "")
	}
}

// stopCatalog ends the catalog's loop and any personal sync, if running, and
// waits for them. Called with mu held.
func (e *enterpriseConn) stopCatalog() {
	e.wgMu.Lock()
	e.stopped = true
	stop := e.stop
	e.stop = nil
	e.bgCtx = nil
	e.wgMu.Unlock()
	if stop != nil {
		stop()
	}
	e.wg.Wait()
}

// kickCatalog asks the catalog's loop to fetch now, and the syncs to look
// again for clones to keep in step.
func (e *enterpriseConn) kickCatalog() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, k := range []chan struct{}{e.kick, e.syncs.kick} {
		if k != nil {
			select {
			case k <- struct{}{}:
			default:
			}
		}
	}
}
