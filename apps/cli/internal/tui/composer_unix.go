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

//go:build darwin || linux

package tui

import (
	"os"
	"os/signal"

	"golang.org/x/sys/unix"
)

// watchResize subscribes to SIGWINCH and returns a channel notified on
// terminal resize together with a synchronous stop function that unsubscribes
// and closes the channel without spawning any goroutines.
func watchResize() (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, unix.SIGWINCH)
	return ch, func() {
		signal.Stop(ch)
		close(ch)
	}
}
