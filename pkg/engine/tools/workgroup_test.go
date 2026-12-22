// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"bytes"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestWorkGroupPanicRecovery(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelError})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	var wg WorkGroup
	var ran atomic.Bool
	wg.Go("panicking-tool-worker", func() {
		panic("tool goroutine boom")
	})
	wg.Go("healthy-tool-worker", func() {
		ran.Store(true)
	})

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("WorkGroup.Wait deadlocked after panic")
	}

	assert.True(t, ran.Load())
	logged := buf.String()
	assert.Contains(t, logged, "background goroutine panicked")
	assert.Contains(t, logged, "panicking-tool-worker")
	assert.Contains(t, logged, "tool goroutine boom")
}
