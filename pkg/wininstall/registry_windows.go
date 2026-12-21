// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package wininstall

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

// WriteEntry writes the app's entry in Add or remove programs.
func WriteEntry(e Entry) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, UninstallKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	for name, v := range e.Strings() {
		if err := k.SetStringValue(name, v); err != nil {
			return err
		}
	}
	for name, v := range e.Numbers() {
		if err := k.SetDWordValue(name, v); err != nil {
			return err
		}
	}
	return nil
}

// DeleteEntry removes the app's entry (none is fine).
func DeleteEntry() error {
	err := registry.DeleteKey(registry.CURRENT_USER, UninstallKey)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

// InstallLocation is the folder the app's entry names ("" without one).
func InstallLocation() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, UninstallKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue("InstallLocation")
	if err != nil {
		return ""
	}
	return v
}

// SetDisplayVersion updates the entry's version after an update, when the
// app was installed with the setup program (else there's no entry, and
// nothing is written).
func SetDisplayVersion(v string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, UninstallKey, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue("DisplayVersion", v)
}
