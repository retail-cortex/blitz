// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework AppKit
#import <AppKit/AppKit.h>

static void blitz_tray_accessory(void) {
  [NSApplication sharedApplication];
  [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
}
*/
import "C"

// menuBarOnly keeps the tray out of the Dock and the app switcher. Inside
// Blitz.app it takes the bundle's Info.plist, which makes it a regular
// app with a Dock icon of its own; an accessory app shows only its menu
// bar item. It runs on the main thread, before systray.Run.
func menuBarOnly() { C.blitz_tray_accessory() }
