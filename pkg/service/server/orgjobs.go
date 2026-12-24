// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/enterprise"
	"github.com/retail-cortex/blitz/pkg/orgsync"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// The service's jobs in Studio (spec_053_enterprise EN-42): a job with
// runs_on: service shows the organization's runs of it, not this
// computer's.

// orgHandle is the handle of the organization workspace cloned at dir.
func (s *Server) orgHandle(dir string) (*enterprise.Client, string, error) {
	c, cfg, err := s.orgClient()
	if err != nil {
		return nil, "", err
	}
	if !c.Status().SignedIn {
		return nil, "", enterpriseError(enterprise.ErrNotSignedIn)
	}
	for handle, sf := range sharedFor(c.URL()) {
		if samePath(sf.Dir, dir) {
			return c, handle, nil
		}
	}
	folder, at := s.orgFolder(c, cfg), filepath.Clean(dir)
	if real, err := canonical(folder); err == nil {
		folder = real
	}
	if real, err := canonical(at); err == nil {
		at = real
	}
	rel, err := filepath.Rel(folder, at)
	handle := filepath.ToSlash(rel)
	if err != nil || !enterprise.ValidHandle(handle) {
		return nil, "", apiError(connect.CodeFailedPrecondition, "NOT_ORG_WORKSPACE", fmt.Errorf("%s isn't one of the organization's workspaces", dir))
	}
	return c, handle, nil
}

func stamp(t *time.Time) *timestamppb.Timestamp {
	if t == nil || t.IsZero() {
		return nil
	}
	return timestamppb.New(*t)
}

func serviceRunMsg(r enterprise.ServiceRun) *pb.ServiceRun {
	m := &pb.ServiceRun{Id: r.ID, Urn: r.URN, Trigger: r.Trigger, Status: r.Status, Note: r.Note, Output: r.Output, CostUsd: r.CostUSD,
		Created: stamp(&r.Created), Ended: stamp(r.Ended), Branch: r.Branch, Artifacts: r.Artifacts, Answer: r.Answer,
		Merged: r.Merged, MergeNote: r.MergeNote}
	if p := r.Pending; p != nil {
		m.Pending = &pb.ServiceRequest{Tool: p.Tool, Kind: p.Kind, Detail: p.Detail}
	}
	return m
}

func (h configService) GetServiceJob(ctx context.Context, r req[pb.GetServiceJobRequest]) (*connect.Response[pb.GetServiceJobResponse], error) {
	c, handle, err := h.s.orgHandle(r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	jobs, err := c.Jobs(ctx)
	if err != nil {
		return nil, enterpriseError(err)
	}
	out, err := h.serviceJob(ctx, c, jobs, handle, r.Msg.Name)
	if err != nil || out != nil {
		return ok2(out, err)
	}
	why, read := h.s.whyNotServiceJob(ctx, c, r.Msg.Workspace, handle, r.Msg.Name, r.Msg.Path)
	// Read just now: it's there, with its runs.
	if out, err := h.serviceJob(ctx, c, read, handle, r.Msg.Name); err != nil || out != nil {
		return ok2(out, err)
	}
	return ok(why)
}

// ok2 is out's response, or err.
func ok2[T any](out *T, err error) (*connect.Response[T], error) {
	if err != nil {
		return nil, err
	}
	return ok(out)
}

// serviceJob is the job name in handle's workspace among jobs, with its
// runs (nil when it isn't there).
func (h configService) serviceJob(ctx context.Context, c *enterprise.Client, jobs []enterprise.ServiceJob, handle, name string) (*pb.GetServiceJobResponse, error) {
	for _, j := range jobs {
		if j.Workspace != handle || j.Name != name {
			continue
		}
		runs, err := c.JobRuns(ctx, j.ID)
		if err != nil {
			return nil, enterpriseError(err)
		}
		out := &pb.GetServiceJobResponse{Found: true, Job: &pb.ServiceJob{Id: j.ID, Urn: j.URN, Name: j.Name, Schedule: j.Schedule, Enabled: j.Enabled}}
		if j.Enabled {
			out.Job.NextRun = stamp(j.NextRun)
		}
		for _, run := range runs {
			out.Runs = append(out.Runs, serviceRunMsg(run))
		}
		return out, nil
	}
	return nil, nil
}

// jobDir is where the service reads a job from (its WORKER.md's folder),
// relative to its workspace.
func jobDir(name string) string { return path.Join(".agents", "workers", name) }

// syncState is the sync's state for the workspace at dir ("" when no
// syncer keeps it in step), and its last failure in Git's words.
func (s *Server) syncState(dir string) (string, string) {
	key, err := canonical(dir)
	if err != nil {
		return "", ""
	}
	s.ent.syncs.mu.Lock()
	defer s.ent.syncs.mu.Unlock()
	for d, rs := range s.ent.syncs.running {
		if k, err := canonical(d); err == nil && k == key {
			st := rs.s.State()
			// One just started hasn't saved yet: it's about to.
			return cmp.Or(st.State, orgsync.Saving), st.Err
		}
	}
	return "", ""
}

// jobHasUnpushedChanges reports whether rel in dir has uncommitted edits or
// commits ahead of remote/main.
func (s *Server) jobHasUnpushedChanges(ctx context.Context, dir, remote, rel string) (bool, error) {
	changed, err := s.gitOut(ctx, dir, "status", "--porcelain", "--untracked-files=all", "--", rel)
	if err != nil {
		return false, err
	}
	if len(strings.TrimSpace(string(changed))) > 0 {
		return true, nil
	}
	// Committed here: is it on main as the service has it? (diff
	// --quiet exits 1 for a difference; anything else is git failing.)
	_, err = s.gitOut(ctx, dir, "diff", "--quiet", remote+"/main", "HEAD", "--", rel)
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee) && ee.ExitCode() == 1:
		return true, nil
	case err != nil:
		return false, err
	default:
		return false, nil
	}
}

// whyNotServiceJob says why the service has no job name in the workspace
// at dir: its WORKER.md isn't where the service reads, its changes aren't
// on main (sync is putting them there, or nothing is), or main has it and
// the service, made to read main now, doesn't run it. read are the jobs
// the service has after reading main now (nil when it didn't).
func (s *Server) whyNotServiceJob(ctx context.Context, c *enterprise.Client, dir, handle, name, file string) (_ *pb.GetServiceJobResponse, read []enterprise.ServiceJob) {
	rel := jobDir(name)
	if file != "" && filepath.Clean(file) != filepath.Join(dir, filepath.FromSlash(rel), "WORKER.md") {
		return &pb.GetServiceJobResponse{Reason: "outside", Detail: rel + "/WORKER.md"}, nil
	}
	_, remote, err := s.orgRemote(c, handle)
	if err != nil {
		return &pb.GetServiceJobResponse{Reason: "not_read", Detail: err.Error()}, nil
	}
	unpushed, err := s.jobHasUnpushedChanges(ctx, dir, remote, rel)
	if err != nil {
		return &pb.GetServiceJobResponse{Reason: "not_read", Detail: err.Error()}, nil
	}
	if unpushed {
		if st, why := s.syncState(dir); st != "" {
			return &pb.GetServiceJobResponse{Reason: "saving", SyncState: st, Detail: why}, nil
		}
		return &pb.GetServiceJobResponse{Reason: "not_pushed"}, nil
	}
	jobs, unrun, err := c.ReadJobs(ctx, handle)
	if err != nil {
		return &pb.GetServiceJobResponse{Reason: "not_read", Detail: err.Error()}, nil
	}
	if why, ok := unrun[name]; ok {
		return &pb.GetServiceJobResponse{Reason: "not_service", Detail: why}, jobs
	}
	return &pb.GetServiceJobResponse{Reason: "not_read"}, jobs
}

// orgRemote is the clone of handle's workspace on this computer and the
// Git remote that's the organization's there; an error when the settings
// that say where clones go can't be read.
func (s *Server) orgRemote(c *enterprise.Client, handle string) (string, string, error) {
	cfg, err := config.Load(s.configDir)
	if err != nil {
		return "", "", err
	}
	dir, remote := orgDir(sharedFor(c.URL()), s.orgFolder(c, cfg), handle)
	return dir, remote, nil
}

func validJobName(n string) bool {
	return n != "" && n != "." && n != ".." && !strings.ContainsAny(n, `/\`)
}

func (s *Server) stageAndPushServiceJob(ctx context.Context, c *enterprise.Client, dir, remote, name, rel string) error {
	if _, err := s.gitOut(ctx, dir, "add", "-A", "--", rel); err != nil {
		return err
	}
	if _, err := s.gitOut(ctx, dir, "diff", "--cached", "--quiet", "--", rel); err != nil {
		who := c.Status().Person.Name
		if who == "" {
			who, _, _ = strings.Cut(c.Status().Person.Email, "@")
		}
		if _, err := s.gitAs(c)(ctx, dir, "commit", "-q", "-m", who+": the job "+name, "--", rel); err != nil {
			return err
		}
	}
	_, err := s.gitOut(ctx, dir, "push", "-q", remote, "HEAD:main")
	return err
}

func (h configService) PushServiceJob(ctx context.Context, r req[pb.PushServiceJobRequest]) (*connect.Response[pb.PushServiceJobResponse], error) {
	c, handle, err := h.s.orgHandle(r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if !validJobName(r.Msg.Name) {
		return nil, invalid(fmt.Errorf("%q isn't a job's name", r.Msg.Name))
	}
	dir, rel := r.Msg.Workspace, jobDir(r.Msg.Name)
	_, remote, err := h.s.orgRemote(c, handle)
	if err != nil {
		return nil, invalid(err)
	}
	if err := h.s.stageAndPushServiceJob(ctx, c, dir, remote, r.Msg.Name, rel); err != nil {
		return nil, apiError(connect.CodeFailedPrecondition, "PUSH_FAILED", fmt.Errorf("couldn't put the job on the workspace's main: %w", err))
	}
	if _, _, err := c.ReadJobs(ctx, handle); err != nil {
		slog.Debug("reading a workspace's jobs", "workspace", handle, "error", err)
	}
	got, err := h.GetServiceJob(ctx, connect.NewRequest(&pb.GetServiceJobRequest{Workspace: dir, Name: r.Msg.Name}))
	if err != nil {
		return nil, err
	}
	return ok(&pb.PushServiceJobResponse{Job: got.Msg})
}

func (h configService) RunServiceJob(ctx context.Context, r req[pb.RunServiceJobRequest]) (*connect.Response[pb.RunServiceJobResponse], error) {
	c, _, err := h.s.orgClient()
	if err != nil {
		return nil, err
	}
	run, err := c.RunJobNow(ctx, r.Msg.JobId)
	if err != nil {
		return nil, enterpriseError(err)
	}
	return ok(&pb.RunServiceJobResponse{Run: serviceRunMsg(run)})
}

func (h configService) SetServiceJobEnabled(ctx context.Context, r req[pb.SetServiceJobEnabledRequest]) (*connect.Response[pb.SetServiceJobEnabledResponse], error) {
	c, _, err := h.s.orgClient()
	if err != nil {
		return nil, err
	}
	if err := c.SetJobEnabled(ctx, r.Msg.JobId, r.Msg.Enabled); err != nil {
		return nil, enterpriseError(err)
	}
	return ok(&pb.SetServiceJobEnabledResponse{})
}

func (h configService) ListServiceJobs(ctx context.Context, _ req[pb.ListServiceJobsRequest]) (*connect.Response[pb.ListServiceJobsResponse], error) {
	c, cfg, err := h.s.orgClient()
	if err != nil {
		return nil, err
	}
	jobs, err := c.Jobs(ctx)
	if err != nil {
		return nil, enterpriseError(err)
	}
	folder, shared := h.s.orgFolder(c, cfg), sharedFor(c.URL())
	out := &pb.ListServiceJobsResponse{}
	for _, j := range jobs {
		if !j.Organization && !enterprise.ValidHandle(j.Workspace) {
			continue
		}
		dir := ""
		if !j.Organization { // the organization's are in no clone of the person's (EN-45)
			dir, _ = orgDir(shared, folder, j.Workspace)
		}
		m := &pb.ServiceJob{Id: j.ID, Urn: j.URN, Name: j.Name, Schedule: j.Schedule, Enabled: j.Enabled, Workspace: j.Workspace, Dir: dir,
			Description: j.Description, Organization: j.Organization}
		if j.Enabled {
			m.NextRun = stamp(j.NextRun)
		}
		out.Jobs = append(out.Jobs, m)
	}
	return ok(out)
}

// orgUsed is u, for model, as the API says it.
func orgUsed(model string, u enterprise.Used) *pb.OrgUsed {
	return &pb.OrgUsed{Model: model, Requests: u.Requests, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CostUsd: u.CostUSD}
}

// byModel is a usage map as a list, the costliest first.
func byModel(m map[string]enterprise.Used) []*pb.OrgUsed {
	out := make([]*pb.OrgUsed, 0, len(m))
	for model, u := range m {
		out = append(out, orgUsed(model, u))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CostUsd != out[j].CostUsd {
			return out[i].CostUsd > out[j].CostUsd
		}
		return out[i].Model < out[j].Model
	})
	return out
}

func (h configService) GetOrgUsage(ctx context.Context, _ req[pb.GetOrgUsageRequest]) (*connect.Response[pb.GetOrgUsageResponse], error) {
	c, _, err := h.s.orgClient()
	if err != nil {
		return nil, err
	}
	u, err := c.Usage(ctx)
	if err != nil {
		return nil, enterpriseError(err)
	}
	out := &pb.GetOrgUsageResponse{Today: byModel(u.Today), Month: byModel(u.Month), PromptLogs: u.PromptLogs}
	for _, l := range u.Limits {
		resets := l.Resets
		out.Limits = append(out.Limits, &pb.OrgLimit{ScopeKind: l.ScopeKind, Period: l.Period, Unit: l.Unit, Model: l.Model, AmountUsd: l.AmountUSD,
			Tokens: l.Tokens, InputTokens: l.InputTokens, OutputTokens: l.OutputTokens, Used: orgUsed(l.Model, l.Used), Resets: stamp(&resets)})
	}
	for _, r := range u.RateLimits {
		out.RateLimits = append(out.RateLimits, &pb.OrgRateLimit{Model: r.Model, PersonRpm: int32(r.PersonRPM), PersonTpm: int32(r.PersonTPM), Rpm: int32(r.RPM), Tpm: int32(r.TPM)})
	}
	return ok(out)
}

func noticesMsg(n enterprise.Notices) *pb.OrgNotices {
	return &pb.OrgNotices{Email: n.Email, Webhook: n.Webhook, EveryRun: n.EveryRun, EmailAvailable: n.EmailAvailable}
}

func (h configService) GetOrgNotices(ctx context.Context, _ req[pb.GetOrgNoticesRequest]) (*connect.Response[pb.GetOrgNoticesResponse], error) {
	c, _, err := h.s.orgClient()
	if err != nil {
		return nil, err
	}
	n, err := c.Notices(ctx)
	if err != nil {
		return nil, enterpriseError(err)
	}
	return ok(&pb.GetOrgNoticesResponse{Notices: noticesMsg(n)})
}

func (h configService) SetOrgNotices(ctx context.Context, r req[pb.SetOrgNoticesRequest]) (*connect.Response[pb.SetOrgNoticesResponse], error) {
	c, _, err := h.s.orgClient()
	if err != nil {
		return nil, err
	}
	in := r.Msg.GetNotices()
	n, err := c.SetNotices(ctx, enterprise.Notices{Email: in.GetEmail(), Webhook: in.GetWebhook(), EveryRun: in.GetEveryRun()})
	if err != nil {
		return nil, enterpriseError(err)
	}
	return ok(&pb.SetOrgNoticesResponse{Notices: noticesMsg(n)})
}
