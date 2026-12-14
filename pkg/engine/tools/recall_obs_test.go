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

package tools

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/session"
)

func obsTestContext(ctx context.Context, sessionID string) agent.Context {
	ic := sessionIC{mockIC: &mockIC{ctx: ctx}, sess: stubSession{id: sessionID}}
	return agent.NewToolContext(ic, "call", &session.EventActions{}, nil)
}

func TestRecallObservationTool(t *testing.T) {
	obsID := "obs_" + strings.Repeat("a", 64)
	next := 4
	type callArgs struct {
		sessionID string
		obsID     string
		offset    int
		limit     int
	}
	tests := []struct {
		name     string
		recaller func(*[]callArgs) ObservationRecaller
		args     map[string]any
		wantCall *callArgs
		wantText string
		wantNext *float64
		wantErr  string
	}{
		{
			name:    "nil recaller returns error",
			args:    map[string]any{"observation_id": obsID},
			wantErr: "observation archive is not available",
		},
		{
			name: "valid recall returns paged output",
			recaller: func(calls *[]callArgs) ObservationRecaller {
				return func(_ context.Context, sessionID, observationID string, offset, limit int) (RecallObservationOutput, error) {
					*calls = append(*calls, callArgs{sessionID, observationID, offset, limit})
					return RecallObservationOutput{
						ObservationID:   observationID,
						Offset:          offset,
						NextOffset:      &next,
						TotalCharacters: 10,
						OffsetUnit:      "unicode_code_points",
						Text:            "hell",
					}, nil
				}
			},
			args: map[string]any{
				"observation_id": obsID,
				"offset":         0,
				"limit":          4,
			},
			wantCall: &callArgs{sessionID: "s-obs", obsID: obsID, offset: 0, limit: 4},
			wantText: "hell",
			wantNext: func() *float64 { v := float64(4); return &v }(),
		},
		{
			name: "error propagation from recaller",
			recaller: func(calls *[]callArgs) ObservationRecaller {
				return func(_ context.Context, sessionID, observationID string, offset, limit int) (RecallObservationOutput, error) {
					*calls = append(*calls, callArgs{sessionID, observationID, offset, limit})
					return RecallObservationOutput{}, errors.New("unknown observation in this session")
				}
			},
			args:     map[string]any{"observation_id": obsID},
			wantCall: &callArgs{sessionID: "s-obs", obsID: obsID},
			wantErr:  "unknown observation in this session",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &Registry{}
			var calls []callArgs
			if tt.recaller != nil {
				r.SetObservationRecaller(tt.recaller(&calls))
			}
			tl := toolOf(t)(NewRecallObservationTool(r))
			ctx := obsTestContext(context.Background(), "s-obs")
			out, err := tl.Run(ctx, tt.args)
			require.NoError(t, err)
			if tt.wantErr != "" {
				assert.Contains(t, errOf(out), tt.wantErr)
			} else {
				assert.Empty(t, errOf(out))
				assert.Equal(t, obsID, out["observation_id"])
				assert.Equal(t, tt.wantText, out["text"])
				assert.Equal(t, "unicode_code_points", out["offset_unit"])
				assert.EqualValues(t, 10, out["total_characters"])
				if tt.wantNext != nil {
					assert.EqualValues(t, *tt.wantNext, out["next_offset"])
				}
			}
			if tt.wantCall != nil {
				require.Len(t, calls, 1)
				assert.Equal(t, *tt.wantCall, calls[0])
			} else {
				assert.Empty(t, calls)
			}
		})
	}
}

func TestRecallObservationOwnerSessionFallback(t *testing.T) {
	obsID := "obs_" + strings.Repeat("b", 64)
	r := &Registry{}
	var tried []string
	r.SetObservationRecaller(func(_ context.Context, sessionID, observationID string, offset, limit int) (RecallObservationOutput, error) {
		tried = append(tried, sessionID)
		if sessionID == "parent-plan-sess" && observationID == obsID {
			return RecallObservationOutput{
				ObservationID:   observationID,
				Offset:          offset,
				TotalCharacters: 12,
				OffsetUnit:      "unicode_code_points",
				Text:            "plan excerpt",
			}, nil
		}
		return RecallObservationOutput{}, errors.New("unknown observation in this session")
	})

	tl := toolOf(t)(NewRecallObservationTool(r))
	// Sub-agent session misses locally and falls back read-only to OwnerSession.
	parentCtx := WithOwnerSession(context.Background(), "parent-plan-sess")
	assert.Equal(t, "parent-plan-sess", OwnerSession(parentCtx))
	assert.Equal(t, "", OwnerSession(context.Background()))

	ctx := obsTestContext(parentCtx, "subagent-coder-1")
	out, err := tl.Run(ctx, map[string]any{"observation_id": obsID})
	require.NoError(t, err)
	assert.Empty(t, errOf(out))
	assert.Equal(t, "plan excerpt", out["text"])
	assert.Equal(t, []string{"subagent-coder-1", "parent-plan-sess"}, tried)

	// Unrelated session without OwnerSession still fails cleanly.
	tried = nil
	otherCtx := obsTestContext(context.Background(), "other-sess")
	out2, err := tl.Run(otherCtx, map[string]any{"observation_id": obsID})
	require.NoError(t, err)
	assert.Contains(t, errOf(out2), "unknown observation in this session")
	assert.Equal(t, []string{"other-sess"}, tried)
}
