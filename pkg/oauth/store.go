// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package oauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/retail-cortex/blitz/pkg/secrets"
)

// keychainKeyPrefix namespaces persistent OAuth credential records inside
// pkg/secrets.Store (Implements: OAUTH-07).
const keychainKeyPrefix = "urn:blitz:global:oauth:"

// maxStoredRecordBytes bounds serialized keychain payloads well below the
// Windows Credential Manager 2560-byte limit and macOS Keychain limits
// (Implements: OAUTH-07).
const maxStoredRecordBytes = 2048

// storedRecord is the compact JSON payload persisted in secrets.Store.
// Short-lived access tokens and ID tokens are never stored here; only the
// refresh token (or a non-expiring static token for providers like classic
// GitHub OAuth Apps), account label, granted scopes, and timestamp are saved
// (Implements: OAUTH-07).
type storedRecord struct {
	RefreshToken      string    `json:"refresh_token,omitempty"`
	StaticAccessToken string    `json:"static_access_token,omitempty"`
	Account           string    `json:"account,omitempty"`
	Scopes            []string  `json:"scopes,omitempty"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// KeychainKey returns the secrets.Store key used for providerID.
func KeychainKey(providerID string) string {
	return keychainKeyPrefix + providerID
}

func loadRecord(store secrets.Store, providerID string) (storedRecord, bool, error) {
	if store == nil {
		return storedRecord{}, false, nil
	}
	raw, err := store.Get(KeychainKey(providerID))
	if errors.Is(err, secrets.ErrNotFound) {
		return storedRecord{}, false, nil
	}
	if err != nil {
		return storedRecord{}, false, fmt.Errorf("reading oauth record for %q: %w", providerID, err)
	}
	var rec storedRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return storedRecord{}, false, fmt.Errorf("decoding oauth record for %q: %w", providerID, err)
	}
	return rec, true, nil
}

func saveRecord(store secrets.Store, providerID string, rec storedRecord) error {
	if store == nil {
		return errors.New("oauth secret store is nil")
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encoding oauth record for %q: %w", providerID, err)
	}
	if len(data) > maxStoredRecordBytes {
		return fmt.Errorf("oauth record for %q is %d bytes, exceeding compact limit of %d bytes", providerID, len(data), maxStoredRecordBytes)
	}
	if err := store.Set(KeychainKey(providerID), string(data)); err != nil {
		return fmt.Errorf("saving oauth record for %q: %w", providerID, err)
	}
	return nil
}

func deleteRecord(store secrets.Store, providerID string) error {
	if store == nil {
		return nil
	}
	err := store.Delete(KeychainKey(providerID))
	if errors.Is(err, secrets.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("deleting oauth record for %q: %w", providerID, err)
	}
	return nil
}
