// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0
package redact

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Values remembered at run time are masked by every redactor, a nil one
// included, and by Mask; short ones are ignored.
func TestRemember(t *testing.T) {
	Remember("remembered-secret-1", "short")
	assert.Equal(t, "x "+mask+" y", New().String("x remembered-secret-1 y"))
	var none *Redactor
	assert.Equal(t, mask, none.String("remembered-secret-1"))
	assert.Equal(t, "a "+mask, Mask("a remembered-secret-1"))
	assert.Equal(t, "short", Mask("short"))
	Remember("remembered-secret-1") // again: once
	assert.Equal(t, mask+mask, Mask("remembered-secret-1remembered-secret-1"))
}
