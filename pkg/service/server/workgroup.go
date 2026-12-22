// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"log/slog"
	"runtime/debug"
	"sync"
)

// workGroup wraps sync.WaitGroup so every background goroutine is tracked,
// waited on cleanly, and protected by recover() so a panic is logged rather
// than crashing blitzd or deadlocking Wait.
type workGroup struct {
	wg sync.WaitGroup
}

// Go starts fn in a tracked goroutine named name, recovering and logging any
// panic with its stack trace.
func (g *workGroup) Go(name string, fn func()) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("background goroutine panicked", "goroutine", name, "panic", r, "stack", string(debug.Stack()))
			}
		}()
		fn()
	}()
}

// Wait blocks until every goroutine started with Go has returned.
func (g *workGroup) Wait() {
	g.wg.Wait()
}
