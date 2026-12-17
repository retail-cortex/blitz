// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// TestApproveRejectsDecisionAlwaysFromRemoteByDefault verifies REM-01 at the
// daemon handler boundary: remote callers cannot grant DECISION_ALWAYS by
// default, while local callers and explicitly-opted-in remote callers can.
func TestApproveRejectsDecisionAlwaysFromRemoteByDefault(t *testing.T) {
	s := New(nil)
	defer s.Close()
	h := sessionService{s}

	cases := []struct {
		name     string
		ctx      context.Context
		decision pb.Decision
		wantCode connect.Code
	}{
		{
			name:     "remote caller DECISION_ALWAYS rejected by default",
			ctx:      WithRemotePolicy(context.Background(), false),
			decision: pb.Decision_DECISION_ALWAYS,
			wantCode: connect.CodePermissionDenied,
		},
		{
			name:     "remote caller DECISION_ONCE reaches broker (unknown request)",
			ctx:      WithRemotePolicy(context.Background(), false),
			decision: pb.Decision_DECISION_ONCE,
			wantCode: connect.CodeNotFound,
		},
		{
			name:     "remote caller DECISION_ALWAYS allowed when explicitly enabled",
			ctx:      WithRemotePolicy(context.Background(), true),
			decision: pb.Decision_DECISION_ALWAYS,
			wantCode: connect.CodeNotFound,
		},
		{
			name:     "local caller DECISION_ALWAYS allowed (reaches broker)",
			ctx:      context.Background(),
			decision: pb.Decision_DECISION_ALWAYS,
			wantCode: connect.CodeNotFound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.Approve(tc.ctx, connect.NewRequest(&pb.ApproveRequest{
				RequestId: "nonexistent-req",
				Decision:  tc.decision,
			}))
			require.Error(t, err)
			assert.Equal(t, tc.wantCode, connect.CodeOf(err))
		})
	}
}

// TestGetServiceInfoSurfacesRemoteStatus verifies REM-03: blitzd exposes
// remote bridge offline/reconnecting state in GetServiceInfo.
func TestGetServiceInfoSurfacesRemoteStatus(t *testing.T) {
	retryAt := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	s := New(nil, WithRemoteStatus(func() *pb.RemoteBridgeStatus {
		return &pb.RemoteBridgeStatus{
			State:  "reconnecting",
			Detail: "network offline",
			Transports: []*pb.RemoteTransportStatus{
				{
					Transport:   "slack",
					State:       "reconnecting",
					Attempt:     3,
					LastError:   "dial timeout",
					NextRetryAt: timestamppb.New(retryAt),
				},
			},
		}
	}))
	srv := httptest.NewServer(s.Handler())
	defer func() { srv.Close(); s.Close() }()

	c := pb.NewWorkspaceServiceClient(http.DefaultClient, srv.URL)
	res, err := c.GetServiceInfo(context.Background(), connect.NewRequest(&pb.GetServiceInfoRequest{}))
	require.NoError(t, err)
	require.NotNil(t, res.Msg.RemoteStatus)
	assert.Equal(t, "reconnecting", res.Msg.RemoteStatus.State)
	assert.Equal(t, "network offline", res.Msg.RemoteStatus.Detail)
	require.Len(t, res.Msg.RemoteStatus.Transports, 1)
	assert.Equal(t, "slack", res.Msg.RemoteStatus.Transports[0].Transport)
	assert.Equal(t, int32(3), res.Msg.RemoteStatus.Transports[0].Attempt)
}
