// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package service runs the Blitz service: every workspace a client opens,
// served over the per-user socket, and the workers' schedules.
package service

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/activity"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/pluginindex"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/engine/workers"
	"github.com/retail-cortex/blitz/pkg/oauth"
	"github.com/retail-cortex/blitz/pkg/observability"
	"github.com/retail-cortex/blitz/pkg/remote"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/retail-cortex/blitz/pkg/service/server"
	"github.com/retail-cortex/blitz/pkg/shellpath"
	"github.com/retail-cortex/blitz/pkg/socket"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// grace is how long turns in progress may finish when the service stops.
const grace = 10 * time.Second

// Options are how the service runs.
type Options struct {
	// Socket is where it listens (socket.DefaultSocket when empty).
	Socket string
	// Config is the configuration file ("" for the usual search).
	Config string
	// Version is reported in the diagnostic log and telemetry.
	Version string
	// IdleExit stops the service after this long with nothing to do (no
	// request, turn or background run); 0 never. For a service a client
	// started on demand, not the login item's.
	IdleExit time.Duration
	// ExitWith stops the service when it reads to its end: the stdin of
	// a private service, a pipe from the client that started it, which
	// closes when that client exits, however it exits. Nil: never. When
	// the service stops first, ExitWith is closed if it's an io.Closer, so
	// the read waiting on it ends; another reader is read until its end.
	ExitWith io.Reader
	// Run are one client's settings for every workspace a private service
	// opens (the CLI's flags for that run).
	Run RunOverrides
	// Private marks a service a client started for a run of its own: it
	// serves that client only, and never runs the workers' schedules (the
	// shared service does; a private one would run them twice, and open
	// every workspace with an enabled worker, keeping it from the others).
	Private bool
	// AdoptPath gives the service the user's login shell's PATH at start:
	// blitzd's, started by the tray, launchd or systemd with the system's
	// bare one (spec_021_service SVC-57). A private service has its
	// terminal's already, and tests' services keep theirs.
	AdoptPath bool
	// Network serves the API to other machines too, beside the socket:
	// for a program that runs the service for many people. Nil for
	// blitzd, which never listens on the network.
	Network *Network
	// RemoteTracker optionally supplies the StatusTracker surfaced in
	// GetServiceInfo for remote-control bridges (REM-03).
	RemoteTracker *remote.StatusTracker
	// RemoteTokens optionally overrides the scoped remote token store (REM-01).
	RemoteTokens *remote.TokenStore
}

// schedules reports whether the service runs the workers' schedules.
func (o Options) schedules(cfg *config.Config) bool { return cfg.Workers.Enabled && !o.Private }

// RunOverrides are a run's settings over the configuration: what the
// CLI's flags set, for the private service it starts for that run.
type RunOverrides struct {
	Model, Agent, Agency string
	// PluginDirs load more plugins; AddDirs are more read-write roots
	// (as sandbox.allowed_paths).
	PluginDirs, AddDirs []string
	// SessionDir keeps sessions elsewhere (--no-session-persistence: a
	// folder the CLI removes).
	SessionDir string
	// TrustProject trusts the project's settings for this run.
	TrustProject bool
	// AppendSystemPrompt is added to the agent's instructions.
	AppendSystemPrompt string
}

// apply sets the overrides on a workspace's configuration.
func (r RunOverrides) apply(cfg *config.Config) {
	if r.Model != "" {
		cfg.Blitz.DefaultModel = r.Model
	}
	if r.Agent != "" {
		cfg.Blitz.DefaultAgent = r.Agent
	}
	if r.Agency != "" {
		cfg.Blitz.AgencyLevel = strings.ToLower(r.Agency)
	}
	cfg.Plugins.Dirs = append(cfg.Plugins.Dirs, r.PluginDirs...)
	cfg.Sandbox.AllowedPaths = append(cfg.Sandbox.AllowedPaths, r.AddDirs...)
	if r.SessionDir != "" {
		cfg.Session.StorageDir = r.SessionDir
	}
}

// adoptUserPath gives the service the login shell's PATH; tests replace it.
var adoptUserPath = shellpath.AdoptUserPath

// Run serves until ctx is done, then lets turns in progress finish for a
// few seconds and removes the socket. A service already answering on the
// socket is an error wrapping socket.ErrRunning.
func Run(ctx context.Context, o Options) error {
	cfg, remoteTracker, remoteMgr, err := prepareRun(ctx, &o)
	if err != nil {
		return err
	}
	warn := func(msg string) { slog.Warn(msg) }
	defer engine.StartObservability(ctx, cfg, o.Version, warn)()

	// One record of enabled workers and their runs, shared by every
	// workspace the service opens.
	store, err := workers.OpenStore(config.ExpandHome("~/.blitz/workers.json"))
	if err != nil {
		return err
	}
	runs := workers.OpenRunLog(config.ExpandHome("~/.blitz/worker-runs"))

	ctx, stop := context.WithCancel(ctx)
	defer stop()

	if !o.Private && o.Socket != "" {
		releaseLock, err := acquireDaemonLock(ctx, o.Socket, daemonLockWait)
		if err != nil {
			if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
				return nil
			}
			return err
		}
		defer releaseLock()
	}

	// The front ends' use, counted once a day (spec_054_active_installs).
	use := &activity.Recorder{Dir: config.ExpandHome("~/.blitz"), Version: o.Version, On: config.CountsUsage, CAFile: config.NetworkCAFile}
	s := newServiceServer(o, cfg, store, runs, use, stop, remoteTracker)
	defer s.Close()
	go server.RetryPings(ctx, use, pingRetry)

	l, err := socket.Listen(o.Socket)
	if err != nil {
		return err
	}
	defer os.Remove(o.Socket)
	go watch(ctx, stop, o, s.IdleFor)
	if o.schedules(cfg) {
		s.StartScheduler(ctx)
	}
	if remoteMgr != nil {
		remoteMgr.Start(ctx)
		defer remoteMgr.Stop()
	}
	fmt.Fprintf(os.Stderr, "Blitz service listening on %s\n", o.Socket)
	slog.Info("serve", "socket", o.Socket)
	netDone := startNetworkServer(ctx, stop, o.Network, s.Handler())
	err = server.Serve(ctx, l, s.Handler(), grace)
	stop()
	if nerr := <-netDone; nerr != nil && !errors.Is(nerr, http.ErrServerClosed) {
		return errors.Join(err, fmt.Errorf("network listener: %w", nerr))
	}
	return err
}

func prepareRun(ctx context.Context, o *Options) (*config.Config, *remote.StatusTracker, *remote.BridgeManager, error) {
	if o.Socket == "" {
		o.Socket = socket.DefaultSocket()
	}
	// The sandbox keeps the model's commands off it (spec_007 SH-23a).
	tools.GuardSocket(o.Socket)
	if o.Network != nil {
		if err := o.Network.check(); err != nil {
			return nil, nil, nil, err
		}
	}
	cfg, err := config.Load(o.Config)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to load configuration: %w", err)
	}
	remoteTracker := o.RemoteTracker
	if remoteTracker == nil {
		remoteTracker = remote.NewStatusTracker()
	}
	remoteMgr, err := configureRemote(ctx, cfg, o, remoteTracker)
	if err != nil {
		return nil, nil, nil, err
	}
	// Started by the tray, launchd or systemd, the service has the system's
	// bare PATH: the terminal's is the one the user's tools and language
	// servers are on.
	if o.AdoptPath {
		if n := adoptUserPath(); n > 0 {
			slog.Info("PATH from the login shell", "added", n)
		}
	}
	return cfg, remoteTracker, remoteMgr, nil
}

func newServiceServer(
	o Options,
	cfg *config.Config,
	store *workers.Store,
	runs *workers.RunLog,
	use *activity.Recorder,
	stop context.CancelFunc,
	remoteTracker *remote.StatusTracker,
) *server.Server {
	// One shared OAuth 2.0 token manager and scoped loopback token broker per
	// blitzd process, shared across all workspaces (Implements: OAUTH-11, OAUTH-13).
	oauthMgr := oauth.NewManager(
		oauth.WithStore(secrets.Default(config.ConfigDir(o.Config))),
		oauth.WithConfigLoader(func() config.OAuthConfig {
			if loaded, err := config.Load(o.Config); err == nil {
				return loaded.OAuth
			}
			return config.OAuthConfig{}
		}),
	)
	oauthBroker := oauth.NewTokenBroker(oauthMgr)

	// One shared per-plugin isolated index manager and broker per blitzd
	// process, shared across all workspaces (Implements: PIDX-09, PIDX-12, PIDX-14).
	pluginsDir := ""
	if cfgDir := config.ConfigDir(o.Config); cfgDir != "" {
		pluginsDir = filepath.Join(cfgDir, "plugins")
	}
	pluginIdxMgr := pluginindex.NewManager(pluginindex.Config{
		BaseDir: pluginsDir,
	})
	pluginIdxBroker := pluginindex.NewBroker(pluginIdxMgr)

	// Each workspace gets its own configuration: a workspace owns and
	// changes it.
	var s *server.Server
	opener := func(ctx context.Context, dir string) (*engine.Workspace, error) {
		wcfg, err := config.LoadWorkspace(o.Config, dir) // its own settings over the global ones
		if err != nil {
			return nil, err
		}
		wcfg.Tools.WorkspaceDir = dir
		// The organization's ID for it (EN-22), and read-only for a Viewer's clone (EN-60).
		wcfg.Tools.OrgWorkspace, wcfg.Tools.ReadOnly = s.OrgWorkspaceFor(ctx, dir)
		o.Run.apply(wcfg)
		w, err := engine.Open(ctx, wcfg, engine.Options{
			Streaming:          true,
			Warn:               func(msg string) { slog.Warn(msg, "workspace", dir) },
			Workers:            store,
			OAuth:              oauthMgr,
			OAuthBroker:        oauthBroker,
			PluginIndex:        pluginIdxMgr,
			PluginIndexBroker:  pluginIdxBroker,
			TrustProject:       o.Run.TrustProject,
			AppendSystemPrompt: o.Run.AppendSystemPrompt,
		})
		if err != nil {
			return nil, err
		}
		if merr := w.ModelErr(); merr != nil {
			slog.Warn("model unavailable", "workspace", dir, "error", engine.ModelErrorSummary(merr, wcfg))
		}
		slog.Info("workspace opened", "workspace", dir)
		return w, nil
	}
	s = server.New(
		opener,
		server.WithScheduler(server.SchedulerConfig{Store: store, Runs: runs, MaxConcurrent: cfg.Workers.Policy.MaxConcurrent}),
		server.WithVersion(o.Version),
		server.WithConfigDir(o.Config),
		server.WithCLIAddDirs(o.Run.AddDirs),
		server.WithLogDir(logDir(cfg)),
		server.WithShutdown(stop),
		server.WithUse(use),
		server.WithOAuth(oauthMgr, oauthBroker),
		server.WithPluginIndex(pluginIdxMgr, pluginIdxBroker),
		server.WithRemoteStatus(func() *pb.RemoteBridgeStatus { return BridgeStatusProto(remoteTracker.Snapshot()) }),
	)
	return s
}

func startNetworkServer(ctx context.Context, stop context.CancelFunc, n *Network, handler http.Handler) <-chan error {
	netDone := make(chan error, 1)
	if n == nil {
		netDone <- nil
		return netDone
	}
	slog.Info("serve", "network", n.Listener.Addr().String())
	go func() {
		serve := server.ServeTLS
		if n.Plain {
			serve = func(ctx context.Context, l net.Listener, h http.Handler, _ *tls.Config, grace time.Duration) error {
				return server.ServePlain(ctx, l, h, grace)
			}
		}
		err := serve(ctx, n.Listener, n.handler(handler), n.TLS, grace)
		if err != nil && ctx.Err() == nil {
			stop() // the socket's service stops with it
		}
		netDone <- err
	}()
	return netDone
}

// daemonLockWait is how long a starting shared service waits for a shutting-down
// instance to release its daemon lock and workspace locks.
var daemonLockWait = grace + 2*time.Second

// pingRetry is how often the service sends the day's pings that failed
// (spec_054_active_installs AI-12).
var pingRetry = time.Hour

// watchEvery is how often watch looks at the service's idle time.
var watchEvery = time.Second

// watch calls stop when the service has been idle for o.IdleExit, or when
// o.ExitWith reaches its end (the client that started it has gone).
func watch(ctx context.Context, stop context.CancelFunc, o Options, idleFor func() time.Duration) {
	if o.ExitWith != nil {
		go func() {
			_, _ = io.Copy(io.Discard, o.ExitWith)
			if ctx.Err() == nil {
				slog.Info("exit: the client that started the service has gone")
			}
			stop()
		}()
		// Stopped first (a Shutdown, a signal): the read ends too.
		if c, ok := o.ExitWith.(io.Closer); ok {
			context.AfterFunc(ctx, func() { _ = c.Close() })
		}
	}
	if o.IdleExit <= 0 {
		return
	}
	t := time.NewTicker(watchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if idleFor() >= o.IdleExit {
				slog.Info("exit: idle", "after", o.IdleExit)
				stop()
				return
			}
		}
	}
}

// logDir is where the service's diagnostic log is, "" when it's off.
func logDir(cfg *config.Config) string {
	if _, on, err := observability.ParseLevel(cfg.Log.Level); err != nil || !on {
		return ""
	}
	return config.ExpandHome(cfg.Log.Dir)
}
