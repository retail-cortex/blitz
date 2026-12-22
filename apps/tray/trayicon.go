// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"sync"
	"time"

	"github.com/retail-cortex/blitz/apps/tray/internal/tray"
)

// pulseEvery is how long each of the pulse's frames shows.
const pulseEvery = 250 * time.Millisecond

// trayIcon is the tray's icon: the service's state, a dot while tasks
// wait, and, while workflows or jobs run, a slow pulse (spec_038_electron
// EL-111) through tray.PulseFrames.
type trayIcon struct {
	mu                     sync.Mutex
	running, waiting, busy bool
	frame                  int
	// stop ends the pulse's loop: it runs only while busy, so an idle
	// tray doesn't wake four times a second.
	stop chan struct{}
}

func newTrayIcon() *trayIcon { return &trayIcon{} }

// set shows the service's state and the tasks' dot (the pulse goes on
// drawing it while something runs).
func (t *trayIcon) set(running, waiting bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.running, t.waiting = running, waiting
	if !t.busy || !running {
		setIcon(running, waiting, 1)
	}
}

// pulse starts or stops the pulse: busy while anything runs.
func (t *trayIcon) pulse(busy bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.busy && !busy {
		t.frame = 0
		setIcon(t.running, t.waiting, 1)
		close(t.stop)
		t.stop = nil
	}
	if !t.busy && busy {
		t.stop = make(chan struct{})
		go t.loop(t.stop)
	}
	t.busy = busy
}

// loop draws the pulse's frames until stop closes.
func (t *trayIcon) loop(stop chan struct{}) {
	tick := time.NewTicker(pulseEvery)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
		}
		t.mu.Lock()
		if t.busy && t.running {
			t.frame = (t.frame + 1) % len(tray.PulseFrames)
			setIcon(t.running, t.waiting, tray.PulseFrames[t.frame])
		}
		t.mu.Unlock()
	}
}
