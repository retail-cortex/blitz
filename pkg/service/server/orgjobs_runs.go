// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/retail-cortex/blitz/pkg/enterprise"
	"github.com/retail-cortex/blitz/pkg/runmerge"
	"github.com/retail-cortex/blitz/pkg/urn"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

func (h configService) TakeServiceRun(ctx context.Context, r req[pb.TakeServiceRunRequest]) (*connect.Response[pb.TakeServiceRunResponse], error) {
	dir := r.Msg.Workspace
	c, handle, err := h.s.orgHandle(dir)
	if err != nil {
		return nil, err
	}
	runs, err := c.JobRuns(ctx, r.Msg.JobId)
	if err != nil {
		return nil, enterpriseError(err)
	}
	i := slices.IndexFunc(runs, func(x enterprise.ServiceRun) bool { return x.ID == r.Msg.RunId })
	if i < 0 {
		return nil, apiError(connect.CodeNotFound, "UNKNOWN_RUN", fmt.Errorf("the job has no run %s", r.Msg.RunId))
	}
	run := runs[i]
	if run.Branch == "" {
		return nil, apiError(connect.CodeFailedPrecondition, "NO_CHANGES", errors.New("the run changed nothing in the workspace"))
	}
	if !run.Merged {
		if err := h.s.mergeRun(ctx, c, dir, handle, run.Branch); err != nil {
			return nil, err
		}
		if run, err = c.RunMerged(ctx, r.Msg.JobId, run.ID); err != nil {
			return nil, enterpriseError(err)
		}
	}
	// The folder takes main now, if sync keeps it in step; a plain clone
	// pulls it.
	if sy := h.s.syncer(dir); sy != nil {
		sy.Remote()
	}
	return ok(&pb.TakeServiceRunResponse{Run: serviceRunMsg(run)})
}

// mergeRun adds branch to the main of handle's workspace (whose clone is at
// dir) through a clone of its own, never touching the folder's files.
func (s *Server) mergeRun(ctx context.Context, c *enterprise.Client, dir, handle, branch string) error {
	_, remote, err := s.orgRemote(c, handle)
	if err != nil {
		return invalid(err)
	}
	url, err := gitText(ctx, dir, "remote", "get-url", remote)
	if err != nil {
		return invalid(fmt.Errorf("the folder's remote %s: %w", remote, err))
	}
	tmp, err := os.MkdirTemp("", "blitz-take-")
	if err != nil {
		return apiError(connect.CodeInternal, "INTERNAL", err)
	}
	defer os.RemoveAll(tmp)
	if err := s.git(ctx, tmp, "clone", "--quiet", "--no-checkout", url, "."); err != nil {
		return apiError(connect.CodeUnavailable, "CLONE_FAILED", fmt.Errorf("cloning the workspace: %w", err))
	}
	who := cmp.Or(c.Status().Person.Name, c.Status().Person.Email)
	git := func(ctx context.Context, args ...string) ([]byte, error) { return s.gitOut(ctx, tmp, args...) }
	switch err := runmerge.IntoMain(ctx, git, "origin", branch, who); {
	case errors.Is(err, runmerge.ErrConflicts):
		return apiError(connect.CodeFailedPrecondition, "CONFLICTS", fmt.Errorf("the run's changes weren't added: %w; they're on its branch %s", err, branch))
	case err != nil:
		return apiError(connect.CodeUnavailable, "PUSH_FAILED", fmt.Errorf("the run's changes weren't added to main: %w", err))
	}
	return nil
}

// artifactsName reads a name of a run's files (or, file, one of them).
func artifactsName(s string, file bool) (urn.Name, error) {
	n, err := urn.Parse(s)
	if err != nil || n.Kind != urn.Artifacts || len(n.IDs) != 3 || (n.Path != "") != file {
		return urn.Name{}, invalid(fmt.Errorf("%q isn't the name of a run's files", s))
	}
	return n, nil
}

func (h configService) ListServiceRunFiles(ctx context.Context, r req[pb.ListServiceRunFilesRequest]) (*connect.Response[pb.ListServiceRunFilesResponse], error) {
	n, err := artifactsName(r.Msg.Artifacts, false)
	if err != nil {
		return nil, err
	}
	c, _, err := h.s.orgClient()
	if err != nil {
		return nil, err
	}
	items, err := c.Children(ctx, n.String())
	if err != nil {
		return nil, enterpriseError(err)
	}
	out := &pb.ListServiceRunFilesResponse{}
	for _, it := range items {
		f, err := urn.Parse(it.URN)
		if err != nil || f.Path == "" {
			continue
		}
		out.Files = append(out.Files, &pb.ServiceRunFile{Urn: f.String(), Path: f.Path, Size: it.Size})
	}
	return ok(out)
}

// maxSave bounds a run's file saved here: the service keeps none larger
// (a variable for tests).
var maxSave int64 = 100 << 20

func (h configService) SaveServiceRunFile(ctx context.Context, r req[pb.SaveServiceRunFileRequest]) (*connect.Response[pb.SaveServiceRunFileResponse], error) {
	n, err := artifactsName(r.Msg.Urn, true)
	if err != nil {
		return nil, err
	}
	c, _, err := h.s.orgClient()
	if err != nil {
		return nil, err
	}
	body, err := c.OpenResource(ctx, n.String())
	if err != nil {
		return nil, enterpriseError(err)
	}
	defer body.Close()
	savedPath, err := saveDownloadFile(body, path.Base(n.Path))
	if err != nil {
		return nil, err
	}
	return ok(&pb.SaveServiceRunFileResponse{Path: savedPath})
}

func saveDownloadFile(body io.Reader, baseName string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", apiError(connect.CodeInternal, "INTERNAL", err)
	}
	dir := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", apiError(connect.CodeInternal, "INTERNAL", err)
	}
	f, err := createUnique(dir, baseName)
	if err != nil {
		return "", apiError(connect.CodeInternal, "INTERNAL", err)
	}
	// One byte past the limit says the file is larger: never saved cut off.
	n2, err := io.Copy(f, io.LimitReader(body, maxSave+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n2 > maxSave {
		_ = os.Remove(f.Name())
		return "", apiError(connect.CodeFailedPrecondition, "UPLOAD_TOO_LARGE",
			fmt.Errorf("%s is larger than the %d MB a run's file may be: open it in the organization's service instead", baseName, maxSave>>20),
			"max_bytes", strconv.FormatInt(maxSave, 10))
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", apiError(connect.CodeUnavailable, "UNREACHABLE", err)
	}
	return f.Name(), nil
}

// createUnique makes a new file named name in dir, or "name (2).ext" and
// on when it's taken.
func createUnique(dir, name string) (*os.File, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 1000; i++ {
		try := name
		if i > 1 {
			try = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		f, err := os.OpenFile(filepath.Join(dir, try), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if !errors.Is(err, os.ErrExist) {
			return f, err
		}
	}
	return nil, fmt.Errorf("no free name for %s in %s", name, dir)
}

// watchRunsRetry is how long WatchServiceRuns waits to follow the
// service's stream again after it drops (a variable for tests).
var watchRunsRetry = 10 * time.Second

func (h configService) WatchServiceRuns(ctx context.Context, _ req[pb.WatchServiceRunsRequest], stream *connect.ServerStream[pb.WatchServiceRunsResponse]) error {
	c, cfg, err := h.s.orgClient()
	if err != nil {
		return err
	}
	folder := h.s.orgFolder(c, cfg)
	shared := sharedFor(c.URL())
	dir := func(handle string) string { d, _ := orgDir(shared, folder, handle); return d }
	send := func(change *pb.ServiceRunChange) error {
		return sendGoingRuns(ctx, c, dir, stream, change)
	}
	if err := send(nil); err != nil {
		return err
	}
	changes := make(chan enterprise.RunChange, 16)
	for {
		stop, err := followServiceRuns(ctx, c, changes, send)
		if stop {
			return err
		}
		// Dropped (offline, the service restarting): again in a while, with
		// the list as it is then.
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(watchRunsRetry):
		}
		_ = send(nil)
	}
}

func sendGoingRuns(
	ctx context.Context,
	c *enterprise.Client,
	dir func(string) string,
	stream *connect.ServerStream[pb.WatchServiceRunsResponse],
	change *pb.ServiceRunChange,
) error {
	list, err := c.GoingRuns(ctx)
	if err != nil {
		return enterpriseError(err)
	}
	out := &pb.WatchServiceRunsResponse{Change: change, Listed: true}
	for _, g := range list {
		if enterprise.ValidHandle(g.Workspace) {
			out.Runs = append(out.Runs, &pb.GoingServiceRun{
				Run: serviceRunMsg(g.ServiceRun), JobId: g.Job, JobName: g.JobName,
				Workspace: g.Workspace, Dir: dir(g.Workspace),
			})
		}
	}
	return stream.Send(out)
}

func isWatchRefusal(err error) bool {
	var ref *enterprise.Refusal
	return errors.Is(err, enterprise.ErrNotSignedIn) || (errors.As(err, &ref) && ref.Status/100 == 4)
}

func followServiceRuns(
	ctx context.Context,
	c *enterprise.Client,
	changes chan enterprise.RunChange,
	send func(*pb.ServiceRunChange) error,
) (bool, error) {
	wctx, cancel := context.WithCancel(ctx)
	ended := make(chan error, 1)
	var wg workGroup
	wg.Go("watch-service-runs", func() {
		watchErr := errors.New("watch runs failed unexpectedly")
		defer func() { ended <- watchErr }()
		watchErr = c.WatchRuns(wctx, func(ch enterprise.RunChange) {
			select {
			case changes <- ch:
			default: // the next change sends the list anyway
			}
		})
	})
	for {
		select {
		case <-ctx.Done():
			cancel()
			wg.Wait()
			return true, nil
		case ch := <-changes:
			if !enterprise.ValidHandle(ch.Workspace) {
				continue
			}
			// A list that can't be had now comes with the next change.
			_ = send(&pb.ServiceRunChange{JobId: ch.Job})
		case err := <-ended:
			cancel()
			wg.Wait()
			if isWatchRefusal(err) {
				return true, enterpriseError(err)
			}
			return false, nil
		}
	}
}

func (h configService) ListServiceApprovals(ctx context.Context, _ req[pb.ListServiceApprovalsRequest]) (*connect.Response[pb.ListServiceApprovalsResponse], error) {
	c, cfg, err := h.s.orgClient()
	if err != nil {
		return nil, err
	}
	list, err := c.PendingRuns(ctx)
	if err != nil {
		return nil, enterpriseError(err)
	}
	folder, shared := h.s.orgFolder(c, cfg), sharedFor(c.URL())
	out := &pb.ListServiceApprovalsResponse{}
	for _, g := range list {
		if !enterprise.ValidHandle(g.Workspace) {
			continue
		}
		dir, _ := orgDir(shared, folder, g.Workspace)
		out.Runs = append(out.Runs, &pb.GoingServiceRun{Run: serviceRunMsg(g.ServiceRun), JobId: g.Job, JobName: g.JobName, Workspace: g.Workspace, Dir: dir})
	}
	return ok(out)
}

func (h configService) AnswerServiceRun(ctx context.Context, r req[pb.AnswerServiceRunRequest]) (*connect.Response[pb.AnswerServiceRunResponse], error) {
	c, _, err := h.s.orgClient()
	if err != nil {
		return nil, err
	}
	run, err := c.AnswerRun(ctx, r.Msg.RunId, r.Msg.Approve, r.Msg.Note)
	if err != nil {
		var ref *enterprise.Refusal
		if errors.As(err, &ref) && ref.Status == 409 {
			return nil, apiError(connect.CodeFailedPrecondition, "ANSWERED", err)
		}
		return nil, enterpriseError(err)
	}
	return ok(&pb.AnswerServiceRunResponse{Run: serviceRunMsg(run)})
}
