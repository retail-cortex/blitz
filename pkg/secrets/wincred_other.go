// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !windows

package secrets

// osStore is nil off Windows: Default picks the Keychain, the Secret
// Service or a file there.
func osStore(string) Store { return nil }
