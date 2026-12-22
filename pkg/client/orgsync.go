// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// OrgSync is an organization workspace's sync on this computer (EN-64):
// State is saved, saving, offline, signed_out, conflicts or refused ("" when
// no sync keeps the workspace in step); Error is why it's offline, signed
// out or refused, in Git's words; Pairs are the files with both versions
// kept (the shared one, this person's); Failed is whether the service
// hasn't got this computer's saves, as the service says.
type OrgSync struct {
	State, Error string
	Pairs        [][2]string
	Failed       bool
}

// OrgSync is the sync of the workspace at dir.
func (s *Settings) OrgSync(ctx context.Context, dir string) (OrgSync, error) {
	res, err := s.c.GetOrgSync(ctx, connect.NewRequest(&pb.GetOrgSyncRequest{Workspace: dir}))
	if err != nil {
		return OrgSync{}, fromAPI(err)
	}
	return orgSync(res.Msg.GetState(), res.Msg.GetError(), res.Msg.GetPairs(), res.Msg.GetFailed()), nil
}

// SaveOrgSync saves the workspace at dir's changes and sends what waits
// now, and is its sync after.
func (s *Settings) SaveOrgSync(ctx context.Context, dir string) (OrgSync, error) {
	res, err := s.c.SaveOrgSync(ctx, connect.NewRequest(&pb.SaveOrgSyncRequest{Workspace: dir}))
	if err != nil {
		return OrgSync{}, fromAPI(err)
	}
	return orgSync(res.Msg.GetState(), res.Msg.GetError(), res.Msg.GetPairs(), res.Msg.GetFailed()), nil
}

func orgSync(state, why string, pairs []*pb.OrgSyncPair, failed bool) OrgSync {
	out := OrgSync{State: state, Error: why, Failed: failed}
	for _, p := range pairs {
		out.Pairs = append(out.Pairs, [2]string{p.GetShared(), p.GetMine()})
	}
	return out
}
