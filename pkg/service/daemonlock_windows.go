// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build windows

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/socket"
	"golang.org/x/sys/windows"
)

const daemonLockPoll = 50 * time.Millisecond

// acquireDaemonLock takes an exclusive OS file lock on socketPath+".lock",
// polling up to wait while a previous daemon instance finishes shutting down.
func acquireDaemonLock(ctx context.Context, socketPath string, wait time.Duration) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lockPath := socketPath + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("daemon lock directory: %w", err)
	}
	pathPtr, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return nil, fmt.Errorf("daemon lock path: %w", err)
	}
	h, err := windows.CreateFile(
		pathPtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("daemon lock open: %w", err)
	}

	deadline := time.Now().Add(wait)
	for {
		var ol windows.Overlapped
		err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol)
		if err == nil {
			var once sync.Once
			return func() {
				once.Do(func() {
					var uol windows.Overlapped
					_ = windows.UnlockFileEx(h, 0, 1, 0, &uol)
					_ = windows.CloseHandle(h)
				})
			}, nil
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			_ = windows.CloseHandle(h)
			return nil, fmt.Errorf("daemon lock: %w", err)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			_ = windows.CloseHandle(h)
			return nil, fmt.Errorf("%w (%s)", socket.ErrRunning, socketPath)
		}
		sleep := min(daemonLockPoll, remaining)
		timer := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = windows.CloseHandle(h)
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
