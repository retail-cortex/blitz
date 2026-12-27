// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package server serves Blitz's API (proto/blitz/v1) over Connect:
// one process holding every workspace a user opens, each an engine.Workspace
// (.agents/specs/005 SRV-01, SRV-02).
// Handlers translate between the protos and the engine; they hold no
// logic of their own.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pings "github.com/retail-cortex/blitz/pkg/activity"
	"github.com/retail-cortex/blitz/pkg/api"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/pluginindex"
	"github.com/retail-cortex/blitz/pkg/engine/workers"
	"github.com/retail-cortex/blitz/pkg/images"
	"github.com/retail-cortex/blitz/pkg/oauth"
	"github.com/retail-cortex/blitz/pkg/scratch"
	"github.com/retail-cortex/blitz/pkg/signin"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// Opener opens the workspace in dir, an absolute directory. The server
// calls it once per workspace; each call must build its own configuration,
// since a workspace owns and changes it.
type Opener func(ctx context.Context, dir string) (*engine.Workspace, error)

// Server holds the open workspaces and serves the API.
type Server struct {
	// use counts the front ends' use (WithUse; spec_054_active_installs).
	use          *pings.Recorder
	open         Opener
	version      string      // reported by GetServiceInfo
	configDir    string      // the settings directory (--config; \"\" for ~/.blitz)
	cliAddDirs   []string    // launch-time --add-dir overrides (ephemeral read-write)
	started      time.Time   // when New ran
	program      os.FileInfo // the executable as it was then (nil if unknown)
	settings     string      // the global settings as they were then (config.RestartStamp)
	logDir       string      // where the diagnostic log is written ("": off)
	shutdown     func()      // stops the service, for Shutdown (nil: it can't)
	sched        *scheduler  // nil: workers aren't run
	broker       *broker
	runs         runs           // background runs
	turns        liveTurns      // turns with an ID, which outlive their streams
	threads      threadProcs    // active threads exposed in blitzd's process table (PR-02)
	evals        evalRuns       // eval runs going on
	sifts        siftRuns       // SIFT self-improvement runs going on (SIFTU-01)
	models       modelLists     // providers' models, for ListModels
	act          activity       // requests served, for IdleFor
	signins      signin.Runner  // providers' sign-ins, one per provider at a time
	ent          enterpriseConn // the organization's service (spec_053_enterprise)
	oauthMu      sync.Mutex
	oauthMgr     *oauth.Manager     // shared OAuth 2.0 token manager (OAUTH-13)
	oauthBrk     *oauth.TokenBroker // shared loopback token broker (OAUTH-11, OAUTH-13)
	oauthFlows   map[string]bool    // in-flight OAuthConnect flows by provider ID (OAUTH-13)
	pluginIdxMu  sync.Mutex
	pluginIdxMgr *pluginindex.Manager // shared per-plugin isolated index manager (PIDX-09, PIDX-14)
	pluginIdxBrk *pluginindex.Broker  // shared plugin index broker (PIDX-12, PIDX-14)
	upkeep       upkeep               // health checks and reflections going
	prWatch      prWatcher            // background PR check/review poller (SRV-07, SES-65)
	prFetch      func(ctx context.Context, w *workspace, prNumber int) (engine.PullRequestStatus, error)
	mcpToken     string      // bearer token guarding /mcp (SRV-08)
	mcpSrv       *mcp.Server // shared MCP server instance for /mcp (SRV-08)
	// remoteStatus returns live remote-control bridge connectivity for GetServiceInfo (REM-03).
	remoteStatus func() *pb.RemoteBridgeStatus

	voice           voices           // the open voice conversations
	scratches       *scratch.Manager // persistent typed scratch files (SCR-01..SCR-10)
	scratchWatchers atomic.Int32     // active WatchScratches streams
	mu              sync.Mutex
	workspaces      map[string]*workspace // by canonical directory
	opening         map[string]*opening   // workspaces being opened, by canonical directory
	opens           workGroup             // openWorkspace calls, which Close waits for
	closed          bool
	procWatchMu     sync.Mutex
	procWatchers    map[chan struct{}]struct{}
}

// opening is a workspace being opened; done is closed when w or err is set.
type opening struct {
	done chan struct{}
	w    *workspace
	err  error
}

const (
	// keptImages is how many images a workspace keeps for later turns
	// (each at most images.MaxEncodedBytes); older ones are forgotten.
	keptImages = 16
	// maxRequestBytes bounds a request message: an added image (up to
	// images.DefaultMaxInput) is the largest.
	maxRequestBytes = 32 << 20
)

// workspace is an open workspace and what the server keeps for it.
type workspace struct {
	*engine.Workspace

	mu            sync.Mutex
	images        map[string]*images.Image // for Turn.image_ids, by ID
	order         []string                 // images' IDs, least recently used first
	stopProcWatch func()
}

// Close unsubscribes from workspace process notifications and closes the
// underlying workspace.
func (w *workspace) Close() error {
	if w.stopProcWatch != nil {
		w.stopProcWatch()
	}
	return w.Workspace.Close()
}

// New returns a server that opens workspaces with open.
func New(open Opener, opts ...Option) *Server {
	s := &Server{open: open, version: "dev", started: time.Now(), program: programFile(), broker: newBroker(), workspaces: map[string]*workspace{}, opening: map[string]*opening{}}
	s.act.last = s.started
	s.upkeep.ctx, s.upkeep.cancel = context.WithCancel(context.Background())
	for _, o := range opts {
		o(s)
	}
	if s.mcpToken == "" {
		s.mcpToken = newMCPToken()
	}
	s.settings = config.RestartStamp(s.configDir)
	globalScratchDir := ""
	if cfg, err := config.Load(s.configDir); err == nil {
		globalScratchDir = cfg.Scratches.GlobalDir
	} else {
		globalScratchDir = os.Getenv("BLITZ_SCRATCH_DIR")
	}
	s.scratches = scratch.NewManager(s.configDir, config.ExpandHome(globalScratchDir))
	return s
}

// Handler serves every service.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	limit := connect.WithHandlerOptions(connect.WithReadMaxBytes(maxRequestBytes), connect.WithInterceptors(reasons{}))
	mux.Handle(pb.NewSessionServiceHandler(sessionService{s}, limit))
	mux.Handle(pb.NewWorkspaceServiceHandler(workspaceService{s}, limit))
	mux.Handle(pb.NewWorkerServiceHandler(workerService{s}, limit))
	mux.Handle(pb.NewConfigServiceHandler(configService{s}, limit))
	mux.Handle(pb.NewFileServiceHandler(fileService{s}, limit))
	mux.Handle(pb.NewLanguageServiceHandler(languageService{s}, limit))
	mux.Handle(pb.NewEnvironmentServiceHandler(environmentService{s}, limit))
	mux.Handle(pb.NewTerminalServiceHandler(terminalService{s}, limit))
	mux.Handle(pb.NewVoiceServiceHandler(voiceService{s}, limit))
	mux.Handle(pb.NewScratchServiceHandler(scratchService{s}, limit))
	mux.Handle("/mcp", s.mcpHandler())
	return s.act.track(s.countUse(mux))
}

// Close closes every workspace, once those being opened are (they close
// themselves, seeing closed); none opens after it.
func (s *Server) Close() error {
	if s.sched != nil {
		s.sched.stop() // runs use their workspace until they end
	}
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.closeMCP()
	s.opens.Wait()
	s.ent.mu.Lock()
	s.ent.stopCatalog()
	s.ent.mu.Unlock()
	s.stopPRWatch()
	s.stopRuns()
	s.stopTurns()
	s.stopEvals()
	s.stopSifts()
	s.stopUpkeep()
	s.mu.Lock()
	open := s.workspaces
	s.workspaces = map[string]*workspace{}
	s.mu.Unlock()
	var errs []error
	for _, w := range open {
		errs = append(errs, w.Close())
	}
	s.oauthMu.Lock()
	brk := s.oauthBrk
	s.oauthBrk = nil
	s.oauthMu.Unlock()
	if brk != nil {
		errs = append(errs, brk.Close())
	}
	s.pluginIdxMu.Lock()
	pBrk := s.pluginIdxBrk
	pMgr := s.pluginIdxMgr
	s.pluginIdxBrk = nil
	s.pluginIdxMgr = nil
	s.pluginIdxMu.Unlock()
	if pBrk != nil {
		errs = append(errs, pBrk.Close())
	}
	if pMgr != nil {
		errs = append(errs, pMgr.Close())
	}
	return errors.Join(errs...)
}

var errServerClosed = errors.New("the service is shutting down")

// apiError is a Connect error with an ErrorInfo detail. kv are metadata
// key-value pairs.
func apiError(code connect.Code, reason string, err error, kv ...string) *connect.Error {
	info := &pb.ErrorInfo{Reason: reason, Message: err.Error()}
	if len(kv) > 0 {
		info.Metadata = map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			info.Metadata[kv[i]] = kv[i+1]
		}
	}
	ce := connect.NewError(code, err)
	if d, derr := connect.NewErrorDetail(info); derr == nil {
		ce.AddDetail(d)
	}
	return ce
}

// toAPI maps internal/app's typed errors to Connect codes and reasons.
func toAPI(err error) error {
	if err == nil {
		return nil
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce
	}
	for _, fn := range []func(error) error{toAPITyped, toAPISearchError, toAPIWorkerError, toAPIPluginError, toAPIOAuthError} {
		if mapped := fn(err); mapped != nil {
			return mapped
		}
	}
	for _, m := range []struct {
		target error
		code   connect.Code
		reason string
	}{
		{api.ErrNoActiveSession, connect.CodeFailedPrecondition, "NO_ACTIVE_SESSION"},
		{api.ErrMaxTurns, connect.CodeResourceExhausted, "MAX_TURNS"},
		{api.ErrUnknownMode, connect.CodeInvalidArgument, "UNKNOWN_MODE"},
		{api.ErrBadRule, connect.CodeInvalidArgument, "BAD_RULE"},
		{api.ErrUnknownCommand, connect.CodeNotFound, "UNKNOWN_COMMAND"},
		{api.ErrBypassNeedsSandbox, connect.CodeFailedPrecondition, "BYPASS_NEEDS_SANDBOX"},
		{api.ErrUnsafeNotHere, connect.CodeFailedPrecondition, "UNSAFE_NOT_HERE"},
		{api.ErrCostLimit, connect.CodeResourceExhausted, "COST_LIMIT"},
		{api.ErrTimeLimit, connect.CodeDeadlineExceeded, "TIME_LIMIT"},
		{api.ErrSnapshotNameTaken, connect.CodeAlreadyExists, "SNAPSHOT_NAME_TAKEN"},
		{api.ErrNoNote, connect.CodeNotFound, "NO_NOTE"},
		{api.ErrNoGoal, connect.CodeNotFound, "NO_GOAL"},
		{api.ErrBadModelRef, connect.CodeInvalidArgument, "BAD_MODEL_REF"},
		{api.ErrInvalidAgency, connect.CodeInvalidArgument, "INVALID_AGENCY"},
		{api.ErrUndoConflict, connect.CodeFailedPrecondition, "UNDO_CONFLICT"},
		{api.ErrNothingToUndo, connect.CodeFailedPrecondition, "NOTHING_TO_UNDO"},
		{api.ErrApprovalsStillSaved, connect.CodeFailedPrecondition, "APPROVALS_STILL_SAVED"},
		{api.ErrSteerTooLate, connect.CodeFailedPrecondition, "STEER_TOO_LATE"},
		{api.ErrSessionBusy, connect.CodeFailedPrecondition, "SESSION_BUSY"},
		{api.ErrSessionOpen, connect.CodeFailedPrecondition, "SESSION_OPEN"},
		{api.ErrSessionNotFound, connect.CodeNotFound, "SESSION_NOT_FOUND"},
		{api.ErrInvalidLifecycle, connect.CodeInvalidArgument, "INVALID_LIFECYCLE"},
		{api.ErrScriptsDisabled, connect.CodeFailedPrecondition, "SCRIPTS_DISABLED"},
		{api.ErrUnknownLocale, connect.CodeInvalidArgument, "UNKNOWN_LOCALE"},
		{api.ErrImagesDisabled, connect.CodeFailedPrecondition, "IMAGES_DISABLED"},
		{api.ErrUnsupportedMedia, connect.CodeFailedPrecondition, "UNSUPPORTED_MEDIA"},
		{api.ErrNoFetch, connect.CodeFailedPrecondition, "NO_FETCH"},
		{api.ErrNoSearch, connect.CodeFailedPrecondition, "NO_SEARCH"},
		{api.ErrNothingToCompact, connect.CodeFailedPrecondition, "NOTHING_TO_COMPACT"},
		{api.ErrOutputLimit, connect.CodeResourceExhausted, "OUTPUT_LIMIT"},
		{api.ErrRefused, connect.CodeFailedPrecondition, "MODEL_REFUSED"},
		{api.ErrBlocked, connect.CodeFailedPrecondition, "BLOCKED"},
		{api.ErrRecitation, connect.CodeFailedPrecondition, "RECITATION"},
		{api.ErrMalformedToolCall, connect.CodeFailedPrecondition, "MALFORMED_TOOL_CALL"},
		{api.ErrContextLength, connect.CodeResourceExhausted, "CONTEXT_LENGTH"},
		{api.ErrUnknownRequest, connect.CodeNotFound, "UNKNOWN_REQUEST"},
	} {
		if errors.Is(err, m.target) {
			return apiError(m.code, m.reason, err)
		}
	}
	if errors.Is(err, context.Canceled) {
		return connect.NewError(connect.CodeCanceled, err)
	}
	return apiError(connect.CodeInternal, "INTERNAL", err)
}

func toAPITyped(err error) error {
	var (
		unknownAgent   *api.UnknownAgentError
		resume         *api.ResumeError
		invalidSetting *api.InvalidSettingError
		unknownSetting *api.UnknownSettingError
		blocked        *api.BlockedError
		invalidWorker  *workers.InvalidError
	)
	switch {
	case errors.As(err, &unknownAgent):
		return apiError(connect.CodeNotFound, "UNKNOWN_AGENT", err, "name", unknownAgent.Name)
	case errors.As(err, &resume):
		return apiError(connect.CodeNotFound, "RESUME_FAILED", err)
	case errors.As(err, &invalidSetting):
		return apiError(connect.CodeInvalidArgument, "INVALID_SETTING", err)
	case errors.As(err, &unknownSetting):
		return apiError(connect.CodeInvalidArgument, "UNKNOWN_SETTING", err, "key", unknownSetting.Key)
	case errors.As(err, &blocked):
		return apiError(connect.CodePermissionDenied, "PROMPT_BLOCKED", err, "reason", blocked.Reason)
	case errors.As(err, &invalidWorker):
		return apiError(connect.CodeFailedPrecondition, "WORKER_INVALID", err)
	default:
		return nil
	}
}

func toAPISearchError(err error) error {
	switch {
	case errors.Is(err, api.ErrSearchDisabled):
		return apiError(connect.CodeFailedPrecondition, "SEARCH_DISABLED", err)
	case errors.Is(err, api.ErrGraphDisabled):
		return apiError(connect.CodeFailedPrecondition, "GRAPH_DISABLED", err)
	case errors.Is(err, api.ErrUnknownSearchSource):
		return apiError(connect.CodeInvalidArgument, "UNKNOWN_SEARCH_SOURCE", err)
	case errors.Is(err, api.ErrEmptySearch):
		return apiError(connect.CodeInvalidArgument, "EMPTY_SEARCH", err)
	case errors.Is(err, api.ErrNoEmbeddings):
		return apiError(connect.CodeFailedPrecondition, "NO_EMBEDDINGS", err)
	case errors.Is(err, api.ErrUnknownSearchMode):
		return apiError(connect.CodeInvalidArgument, "UNKNOWN_SEARCH_MODE", err)
	case errors.Is(err, api.ErrNotRewindPoint):
		return apiError(connect.CodeInvalidArgument, "NOT_REWIND_POINT", err)
	case errors.Is(err, api.ErrCantRewindConversation):
		return apiError(connect.CodeFailedPrecondition, "CANT_REWIND_CONVERSATION", err)
	case errors.Is(err, api.ErrUnknownRewindMode):
		return apiError(connect.CodeInvalidArgument, "UNKNOWN_REWIND_MODE", err)
	default:
		return nil
	}
}

func toAPIWorkerError(err error) error {
	switch {
	case errors.Is(err, api.ErrUnknownWorker):
		return apiError(connect.CodeNotFound, "UNKNOWN_WORKER", err)
	case errors.Is(err, api.ErrWorkerNotEnabled):
		return apiError(connect.CodeFailedPrecondition, "WORKER_DISABLED", err)
	case errors.Is(err, api.ErrRunInProgress):
		return apiError(connect.CodeFailedPrecondition, "RUN_IN_PROGRESS", err)
	case errors.Is(err, api.ErrWorkersDisabled):
		return apiError(connect.CodeFailedPrecondition, "WORKERS_DISABLED", err)
	case errors.Is(err, api.ErrHashMismatch):
		return apiError(connect.CodeFailedPrecondition, "HASH_MISMATCH", err)
	case errors.Is(err, api.ErrWorkerExists):
		return apiError(connect.CodeAlreadyExists, "WORKER_EXISTS", err)
	case errors.Is(err, api.ErrUnknownProcess):
		return apiError(connect.CodeNotFound, "UNKNOWN_PROCESS", err)
	case errors.Is(err, api.ErrProjectChanged):
		return apiError(connect.CodeFailedPrecondition, "PROJECT_CHANGED", err)
	case errors.Is(err, api.ErrUnknownTask):
		return apiError(connect.CodeNotFound, "UNKNOWN_TASK", err)
	default:
		return nil
	}
}

// toAPIPluginError maps plugin errors (Implements: SRV-09, PLG-50, PLG-52, PLG-53, PLG-54, PLG-55).
func toAPIPluginError(err error) error {
	switch {
	case errors.Is(err, api.ErrPluginNotFound):
		return apiError(connect.CodeNotFound, "PLUGIN_NOT_FOUND", err)
	case errors.Is(err, api.ErrPluginNotTrusted):
		return apiError(connect.CodeFailedPrecondition, "PLUGIN_NOT_TRUSTED", err)
	case errors.Is(err, api.ErrPluginHashMismatch):
		return apiError(connect.CodeFailedPrecondition, "PLUGIN_HASH_MISMATCH", err)
	case errors.Is(err, api.ErrPluginNoCLI):
		return apiError(connect.CodeFailedPrecondition, "PLUGIN_NO_CLI", err)
	case errors.Is(err, api.ErrPluginCommandNotFound):
		return apiError(connect.CodeNotFound, "PLUGIN_COMMAND_NOT_FOUND", err)
	case errors.Is(err, api.ErrPluginOrgDisabled):
		return apiError(connect.CodePermissionDenied, "PLUGIN_ORG_DISABLED", err)
	case errors.Is(err, api.ErrPluginSandboxUnavailable):
		return apiError(connect.CodeFailedPrecondition, "PLUGIN_SANDBOX_UNAVAILABLE", err)
	case errors.Is(err, api.ErrPluginGoUnavailable):
		return apiError(connect.CodeFailedPrecondition, "PLUGIN_GO_UNAVAILABLE", err)
	case errors.Is(err, api.ErrPluginApplyExpired):
		return apiError(connect.CodeNotFound, "PLUGIN_APPLY_EXPIRED", err)
	case errors.Is(err, api.ErrPluginIndexNotDeclared):
		return apiError(connect.CodeFailedPrecondition, "PLUGIN_INDEX_NOT_DECLARED", err)
	default:
		return nil
	}
}

// toAPIOAuthError maps OAuth 2.0 provider errors to Connect codes and ErrorInfo
// reasons (Implements: OAUTH-12, OAUTH-13).
func toAPIOAuthError(err error) error {
	switch {
	case errors.Is(err, oauth.ErrNotConnected):
		return apiError(connect.CodeFailedPrecondition, "OAUTH_NOT_CONNECTED", err)
	case errors.Is(err, oauth.ErrReauthRequired):
		return apiError(connect.CodeUnauthenticated, "OAUTH_REAUTH_REQUIRED", err)
	case errors.Is(err, oauth.ErrInsufficientScopes):
		return apiError(connect.CodePermissionDenied, "OAUTH_INSUFFICIENT_SCOPES", err)
	case errors.Is(err, oauth.ErrUnknownProvider):
		return apiError(connect.CodeNotFound, "OAUTH_UNKNOWN_PROVIDER", err)
	case errors.Is(err, oauth.ErrInvalidConfig):
		return invalid(err)
	default:
		return nil
	}
}

// reasons gives every error a handler returns its ErrorInfo (SVC-30): an
// error that isn't a Connect error goes through toAPI, and a Connect error
// with no ErrorInfo gets one, its reason its code's name (INVALID_ARGUMENT,
// INTERNAL, ...). A call cancelled or out of time is left as it is, so a
// client reads it as its context's own error.
type reasons struct{}

func (reasons) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, r connect.AnyRequest) (res connect.AnyResponse, err error) {
		defer func() {
			if p := recover(); p != nil {
				proc := ""
				if r != nil {
					proc = r.Spec().Procedure
				}
				slog.ErrorContext(ctx, "rpc handler panicked", "procedure", proc, "panic", p, "stack", string(debug.Stack()))
				err = apiError(connect.CodeInternal, "INTERNAL", fmt.Errorf("internal panic: %v", p))
			}
		}()
		res, err = next(ctx, r)
		return res, withReason(err)
	}
}

func (reasons) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (reasons) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) (err error) {
		defer func() {
			if p := recover(); p != nil {
				proc := ""
				if conn != nil {
					proc = conn.Spec().Procedure
				}
				slog.ErrorContext(ctx, "rpc stream handler panicked", "procedure", proc, "panic", p, "stack", string(debug.Stack()))
				err = apiError(connect.CodeInternal, "INTERNAL", fmt.Errorf("internal panic: %v", p))
			}
		}()
		return withReason(next(ctx, conn))
	}
}

// withReason is err with its ErrorInfo, as reasons gives it.
func withReason(err error) error {
	if err == nil {
		return nil
	}
	var ce *connect.Error
	if !errors.As(err, &ce) {
		err = toAPI(err)
		if !errors.As(err, &ce) {
			return err
		}
	}
	if ce.Code() == connect.CodeCanceled || ce.Code() == connect.CodeDeadlineExceeded {
		return ce
	}
	for _, d := range ce.Details() {
		if v, derr := d.Value(); derr == nil {
			if _, ok := v.(*pb.ErrorInfo); ok {
				return ce
			}
		}
	}
	return apiError(ce.Code(), strings.ToUpper(ce.Code().String()), errors.New(ce.Message()))
}

// errorInfo is err as an ErrorInfo message, for errors reported inside a
// response rather than as the call's error.
func errorInfo(err error) *pb.ErrorInfo {
	if err == nil {
		return nil
	}
	var ce *connect.Error
	if errors.As(toAPI(err), &ce) {
		for _, d := range ce.Details() {
			if v, derr := d.Value(); derr == nil {
				if info, ok := v.(*pb.ErrorInfo); ok {
					return info
				}
			}
		}
	}
	return &pb.ErrorInfo{Reason: "INTERNAL", Message: err.Error()}
}
