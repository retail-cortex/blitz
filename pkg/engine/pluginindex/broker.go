// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pluginindex

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/retail-cortex/blitz/pkg/urn"
)

const (
	// MaxBrokerRequestBytes caps each JSON request body accepted by Broker
	// (4 MiB; Implements: PIDX-12).
	MaxBrokerRequestBytes int64 = 4 << 20

	// DefaultBrokerRateLimit is the default sustained requests/sec per lease
	// (Implements: PIDX-12).
	DefaultBrokerRateLimit = 60.0

	// DefaultBrokerRateBurst is the default burst capacity per lease
	// (Implements: PIDX-12).
	DefaultBrokerRateBurst = 120

	// maxUnixSocketPathLen leaves margin below macOS's 104-byte sun_path limit.
	maxUnixSocketPathLen = 96
)

var (
	// ErrBrokerClosed indicates a lease was requested after Broker.Close
	// (Implements: PIDX-12).
	ErrBrokerClosed = errors.New("plugin index broker is closed")

	// ErrInvalidLease indicates malformed or empty lease parameters
	// (Implements: PIDX-12).
	ErrInvalidLease = errors.New("invalid plugin index lease request")
)

// LeaseRequest specifies the scoped capabilities and transport for a single
// plugin execution lease (Implements: PIDX-12).
type LeaseRequest struct {
	Plugin      string
	AllowSearch bool
	AllowGraph  bool
	AllowRead   bool
	AllowWrite  bool
	// UseUnixSocket allocates a per-lease Unix domain socket in a private
	// temp directory outside ~/.blitz/run for offline (network = false) POSIX
	// micro-CLIs. When false, the lease uses the loopback HTTP server.
	UseUnixSocket bool
}

// IndexLease represents a scoped, revocable bearer credential granting one
// plugin process access strictly to urn:blitz:plugins:<Plugin>
// (Implements: PIDX-12).
type IndexLease struct {
	ID          string
	Plugin      string
	URNPrefix   string
	Token       string
	URL         string
	SocketPath  string
	AllowSearch bool
	AllowGraph  bool
	AllowRead   bool
	AllowWrite  bool
}

// Env returns the environment variables that wire a sandboxed plugin process
// to this lease (Implements: PIDX-12).
func (l IndexLease) Env() []string {
	env := make([]string, 0, 3)
	if l.SocketPath != "" {
		env = append(env, plugins.IndexSocketEnvVar+"="+l.SocketPath)
	} else if l.URL != "" {
		env = append(env, plugins.IndexURLEnvVar+"="+l.URL)
	}
	if l.Token != "" {
		env = append(env, plugins.IndexBrokerTokenEnvVar+"="+l.Token)
	}
	if l.URNPrefix != "" {
		env = append(env, plugins.IndexNamespaceEnvVar+"="+l.URNPrefix)
	}
	return env
}

// BrokerOption customizes a Broker.
type BrokerOption func(*Broker)

// WithMaxRequestBytes overrides the maximum JSON request body size accepted by
// the broker (default 4 MiB; Implements: PIDX-12).
func WithMaxRequestBytes(n int64) BrokerOption {
	return func(b *Broker) {
		if n > 0 {
			b.maxReqBytes = n
		}
	}
}

// WithRateLimit configures the per-lease token bucket rate limiter
// (Implements: PIDX-12).
func WithRateLimit(rps float64, burst int) BrokerOption {
	return func(b *Broker) {
		if rps > 0 && burst > 0 {
			b.rateRPS = rps
			b.rateBurst = burst
		}
	}
}

// WithBrokerNow overrides the clock used by per-lease rate limiters for
// deterministic testing (Implements: PIDX-12).
func WithBrokerNow(fn func() time.Time) BrokerOption {
	return func(b *Broker) {
		if fn != nil {
			b.now = fn
		}
	}
}

// WithSocketTempDir sets the parent directory used for per-lease Unix sockets.
// Paths inside ~/.blitz/run are always rejected.
func WithSocketTempDir(dir string) BrokerOption {
	return func(b *Broker) {
		b.sockBaseDir = strings.TrimSpace(dir)
	}
}

type leaseRateLimiter struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func newLeaseRateLimiter(rps float64, burst int, now time.Time) *leaseRateLimiter {
	b := float64(burst)
	return &leaseRateLimiter{rate: rps, burst: b, tokens: b, last: now}
}

func (l *leaseRateLimiter) allow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.After(l.last) {
		l.tokens = min(l.burst, l.tokens+now.Sub(l.last).Seconds()*l.rate)
		l.last = now
	}
	if l.tokens < 1.0 {
		return false
	}
	l.tokens -= 1.0
	return true
}

type activeLease struct {
	id          string
	plugin      string
	urnName     urn.Name
	urnPrefix   string
	tokenBytes  []byte
	allowSearch bool
	allowGraph  bool
	allowRead   bool
	allowWrite  bool
	limiter     *leaseRateLimiter

	sockDir  string
	sockPath string
	sockSrv  *http.Server
	sockDone chan struct{}
}

// Broker issues scoped, revocable bearer leases binding sandboxed plugins
// strictly to their urn:blitz:plugins:<name> namespace over loopback HTTP or
// per-lease Unix domain sockets (Implements: PIDX-12).
type Broker struct {
	mgr         *Manager
	maxReqBytes int64
	rateRPS     float64
	rateBurst   int
	now         func() time.Time
	sockBaseDir string

	mu      sync.Mutex
	closed  bool
	url     string
	srv     *http.Server
	srvDone chan struct{}
	leases  map[string]*activeLease
}

// NewBroker constructs a lazily started plugin index Broker backed by mgr
// (Implements: PIDX-12).
func NewBroker(mgr *Manager, opts ...BrokerOption) *Broker {
	b := &Broker{
		mgr:         mgr,
		maxReqBytes: MaxBrokerRequestBytes,
		rateRPS:     DefaultBrokerRateLimit,
		rateBurst:   DefaultBrokerRateBurst,
		now:         time.Now,
		leases:      make(map[string]*activeLease),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	return b
}

func (b *Broker) validateLeaseRequest(req LeaseRequest) (urn.Name, error) {
	if b == nil || b.mgr == nil {
		return urn.Name{}, errors.New("plugin index broker has no manager")
	}
	u, err := b.mgr.PluginURN(req.Plugin)
	if err != nil {
		return urn.Name{}, fmt.Errorf("%w: %v", ErrInvalidLease, err)
	}
	if !req.AllowSearch && !req.AllowGraph {
		return urn.Name{}, fmt.Errorf("%w: lease requires search or graph capability", ErrInvalidLease)
	}
	if !req.AllowRead && !req.AllowWrite {
		return urn.Name{}, fmt.Errorf("%w: lease requires read or write access", ErrInvalidLease)
	}
	return u, nil
}

// IssueLease mints a 32-byte base64url bearer token bound strictly to
// urn:blitz:plugins:<req.Plugin>, registers the token with pkg/redact.Remember,
// and starts either the shared loopback HTTP server or a per-lease Unix domain
// socket listener outside ~/.blitz/run (Implements: PIDX-12).
func (b *Broker) IssueLease(req LeaseRequest) (IndexLease, error) {
	u, err := b.validateLeaseRequest(req)
	if err != nil {
		return IndexLease{}, err
	}
	token := randomBearerToken(32)
	id := randomLeaseID(16)
	lease := &activeLease{
		id:          id,
		plugin:      u.IDs[0],
		urnName:     u,
		urnPrefix:   u.Namespace(),
		tokenBytes:  []byte(token),
		allowSearch: req.AllowSearch,
		allowGraph:  req.AllowGraph,
		allowRead:   req.AllowRead,
		allowWrite:  req.AllowWrite,
		limiter:     newLeaseRateLimiter(b.rateRPS, b.rateBurst, b.now()),
	}

	baseURL, sockPath, err := b.registerLease(lease, token, req.UseUnixSocket)
	if err != nil {
		return IndexLease{}, err
	}
	return IndexLease{
		ID:          id,
		Plugin:      lease.plugin,
		URNPrefix:   lease.urnPrefix,
		Token:       token,
		URL:         baseURL,
		SocketPath:  sockPath,
		AllowSearch: lease.allowSearch,
		AllowGraph:  lease.allowGraph,
		AllowRead:   lease.allowRead,
		AllowWrite:  lease.allowWrite,
	}, nil
}

func (b *Broker) registerLease(lease *activeLease, token string, useUnix bool) (baseURL, sockPath string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return "", "", ErrBrokerClosed
	}
	if useUnix {
		if err := b.startUnixLeaseLocked(lease); err != nil {
			return "", "", err
		}
		sockPath = lease.sockPath
	} else {
		if err := b.ensureHTTPStartedLocked(); err != nil {
			return "", "", err
		}
		baseURL = b.url
	}
	redact.Remember(token)
	b.leases[lease.id] = lease
	return baseURL, sockPath, nil
}

func (b *Broker) ensureHTTPStartedLocked() error {
	if b.srv != nil {
		return nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("starting plugin index HTTP listener: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	srv := &http.Server{Handler: b.newMux(""), ReadHeaderTimeout: 5 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ln)
	}()
	b.srv = srv
	b.srvDone = done
	b.url = fmt.Sprintf("http://127.0.0.1:%d", port)
	return nil
}

func (b *Broker) startUnixLeaseLocked(lease *activeLease) error {
	sockDir, err := b.makeLeaseSocketDir()
	if err != nil {
		return err
	}
	sockPath := filepath.Join(sockDir, "index.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		_ = os.RemoveAll(sockDir)
		return fmt.Errorf("starting plugin index Unix socket listener: %w", err)
	}
	_ = os.Chmod(sockPath, 0o600)

	srv := &http.Server{Handler: b.newMux(lease.id), ReadHeaderTimeout: 5 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ln)
	}()
	lease.sockDir = sockDir
	lease.sockPath = sockPath
	lease.sockSrv = srv
	lease.sockDone = done
	return nil
}

func (b *Broker) makeLeaseSocketDir() (string, error) {
	runDir := canonicalOrClean(config.ExpandHome("~/.blitz/run"))
	candidates := []string{b.sockBaseDir}
	if b.sockBaseDir == "" {
		candidates = []string{os.TempDir()}
		if runtime.GOOS != "windows" {
			candidates = append(candidates, "/tmp")
		}
	}
	var lastErr error
	for _, base := range candidates {
		dir, err := os.MkdirTemp(base, "bzi-")
		if err != nil {
			lastErr = err
			continue
		}
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		if isUnderDir(dir, runDir) {
			_ = os.RemoveAll(dir)
			lastErr = fmt.Errorf("plugin index socket directory %q must be outside %q", dir, runDir)
			continue
		}
		sockPath := filepath.Join(dir, "index.sock")
		if runtime.GOOS != "windows" && len(sockPath) > maxUnixSocketPathLen {
			_ = os.RemoveAll(dir)
			lastErr = fmt.Errorf("unix socket path %q exceeds %d bytes", sockPath, maxUnixSocketPathLen)
			continue
		}
		return dir, nil
	}
	return "", fmt.Errorf("creating plugin index socket dir: %w", lastErr)
}

func canonicalOrClean(p string) string {
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(real)
	}
	return p
}

func isUnderDir(path, base string) bool {
	if path == "" || base == "" {
		return false
	}
	p := filepath.Clean(path)
	b := filepath.Clean(base)
	return p == b || strings.HasPrefix(p, b+string(filepath.Separator))
}

// Revoke immediately invalidates the lease with leaseID and tears down any
// per-lease Unix domain socket listener and directory (Implements: PIDX-12).
func (b *Broker) Revoke(leaseID string) {
	if b == nil || leaseID == "" {
		return
	}
	b.mu.Lock()
	lease := b.leases[leaseID]
	delete(b.leases, leaseID)
	b.mu.Unlock()
	if lease != nil {
		stopLeaseSocket(lease)
	}
}

// RevokePlugin immediately invalidates all active leases issued for plugin,
// tears down any per-lease Unix domain socket listeners and directories, and
// returns the number of leases revoked (Implements: PIDX-12).
func (b *Broker) RevokePlugin(plugin string) int {
	if b == nil {
		return 0
	}
	target := strings.ToLower(strings.TrimSpace(plugin))
	if target == "" {
		return 0
	}
	b.mu.Lock()
	var revoked []*activeLease
	for id, l := range b.leases {
		if l.plugin == target {
			revoked = append(revoked, l)
			delete(b.leases, id)
		}
	}
	b.mu.Unlock()
	for _, l := range revoked {
		stopLeaseSocket(l)
	}
	return len(revoked)
}

// Close revokes all active leases, tears down all per-lease Unix domain socket
// listeners, and shuts down the loopback HTTP server (Implements: PIDX-12).
func (b *Broker) Close() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	active := make([]*activeLease, 0, len(b.leases))
	for _, l := range b.leases {
		active = append(active, l)
	}
	clear(b.leases)
	srv := b.srv
	done := b.srvDone
	b.mu.Unlock()

	for _, l := range active {
		stopLeaseSocket(l)
	}
	if srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := srv.Shutdown(ctx)
	if err != nil {
		_ = srv.Close()
	}
	<-done
	return err
}

func stopLeaseSocket(lease *activeLease) {
	if lease.sockSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := lease.sockSrv.Shutdown(ctx); err != nil {
			_ = lease.sockSrv.Close()
		}
		cancel()
		if lease.sockDone != nil {
			<-lease.sockDone
		}
	}
	if lease.sockDir != "" {
		_ = os.RemoveAll(lease.sockDir)
	}
}

func (b *Broker) authenticate(authHeader, pinnedLeaseID string) (*activeLease, bool) {
	const prefix = "Bearer "
	if !strings.HasPrefix(authHeader, prefix) {
		return nil, false
	}
	presented := []byte(strings.TrimSpace(authHeader[len(prefix):]))
	if len(presented) == 0 {
		return nil, false
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, false
	}
	var matched *activeLease
	for _, lease := range b.leases {
		if subtle.ConstantTimeCompare(lease.tokenBytes, presented) == 1 {
			matched = lease
		}
	}
	if matched == nil || (pinnedLeaseID != "" && matched.id != pinnedLeaseID) {
		return nil, false
	}
	return matched, true
}

func randomBearerToken(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return base64.RawURLEncoding.EncodeToString(buf)
}

func randomLeaseID(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
