// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tui

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// noticeBackend has one notice waiting.
type noticeBackend struct {
	api.Backend
	notices []string
}

func (b *noticeBackend) TakeProcessNotices(string) []string {
	n := b.notices
	b.notices = nil
	return n
}

func TestWatchNotices(t *testing.T) {
	old := noticePoll
	noticePoll = 10 * time.Millisecond
	t.Cleanup(func() { noticePoll = old })
	app := newTestApp(t, nil)
	_, err := app.Workspace.NewSession()
	require.NoError(t, err)
	app.Workspace = &noticeBackend{Backend: app.Workspace, notices: []string{"Background process 1 (`make`) exited with code 2"}}

	ctx, stop := watchNotices(context.Background(), app)
	defer stop()
	select {
	case <-ctx.Done():
		assert.True(t, errors.Is(context.Cause(ctx), errNoticeDue))
	case <-time.After(5 * time.Second):
		t.Fatal("the notice didn't interrupt the prompt")
	}
	assert.True(t, app.hasNotices())

	// Nothing waiting: the prompt isn't interrupted.
	quiet, stopQuiet := watchNotices(context.Background(), &App{Workspace: &noticeBackend{Backend: app.Workspace}})
	time.Sleep(50 * time.Millisecond)
	assert.NoError(t, quiet.Err())
	stopQuiet()
}
