// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package skillaudit

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPlaywrightAuditRules(t *testing.T) {
	const pwHdr = "import { test, expect } from '@playwright/test';\n"
	longLit := "https://staging-checkout.internal.example.com/orders/confirmation"
	dupSpec := fmt.Sprintf("%sconst u = %q;\n", pwHdr, longLit)

	cases := []struct {
		name      string
		files     map[string][]byte
		wantCount int
		wantRule  string
		wantHit   bool
	}{
		{
			name:      "clean accessible playwright spec ignores unit tests",
			files:     map[string][]byte{"e2e/checkout.spec.ts": []byte(pwHdr + "test('submits', async ({ page }) => {\n  await page.goto('/checkout');\n  await expect(page.getByRole('status')).toHaveText('OK');\n});\n"), "src/app.test.ts": []byte("import { it, expect } from 'vitest';\nit('unit', () => expect(1).toBe(1));\n")},
			wantCount: 1, wantRule: "playwright-wait-timeout", wantHit: false,
		},
		{
			name:      "waitForTimeout flagged",
			files:     map[string][]byte{"e2e/sleep.spec.ts": []byte(pwHdr + "test('s', async ({ page }) => {\n  await page.waitForTimeout(2000);\n});\n")},
			wantCount: 1,
			wantRule:  "playwright-wait-timeout",
			wantHit:   true,
		},
		{
			name:      "test.only flagged",
			files:     map[string][]byte{"tests/auth.spec.ts": []byte(pwHdr + "test.only('login', async ({ page }) => {\n  await page.goto('/login');\n});\n")},
			wantCount: 1,
			wantRule:  "playwright-focused-test",
			wantHit:   true,
		},
		{
			name:      "page.pause flagged",
			files:     map[string][]byte{"e2e/debug.spec.ts": []byte(pwHdr + "test('dbg', async ({ page }) => {\n  await page.pause();\n});\n")},
			wantCount: 1,
			wantRule:  "playwright-page-pause",
			wantHit:   true,
		},
		{
			name:      "fragile xpath locator flagged",
			files:     map[string][]byte{"e2e/locators.spec.ts": []byte(pwHdr + "test('loc', async ({ page }) => {\n  await page.locator('//div[@class=\"btn\"]').click();\n});\n")},
			wantCount: 1,
			wantRule:  "playwright-fragile-locator",
			wantHit:   true,
		},
		{
			name:      "branching inside test flagged",
			files:     map[string][]byte{"e2e/branch.spec.ts": []byte(pwHdr + "test('cond', async ({ page }) => {\n  if (await page.getByText('X').isVisible()) {\n    await page.goto('/');\n  }\n});\n")},
			wantCount: 1,
			wantRule:  "test-branching",
			wantHit:   true,
		},
		{
			name:      "monolithic spec flagged",
			files:     map[string][]byte{"playwright.config.ts": []byte(pwHdr + strings.Repeat("// line\n", 460))},
			wantCount: 1,
			wantRule:  "monolithic-file",
			wantHit:   true,
		},
		{
			name:      "repeated long literal across specs flagged",
			files:     map[string][]byte{"e2e/a.spec.ts": []byte(dupSpec), "e2e/b.spec.ts": []byte(dupSpec)},
			wantCount: 2,
			wantRule:  "dry-repeated-literal",
			wantHit:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep := runReport(t, memWorkspace{files: tc.files}, "playwright.audit")
			assert.Equal(t, "playwright.audit", rep.Analyzer)
			assert.Equal(t, tc.wantCount, rep.FilesScanned)
			assert.Equal(t, tc.wantHit, hasRule(rep, tc.wantRule), "findings: %+v", rep.Findings)
		})
	}
}

func TestPlaywrightAuditEdgeCases(t *testing.T) {
	ws := memWorkspace{files: map[string][]byte{
		"e2e/types.d.ts": []byte("declare module '@playwright/test';\n"),
		"e2e/extra.ts":   []byte("// comment\n}\nconst a = 1;\nconst b = 2;\n"),
	}}
	rep := runReport(t, ws, "playwright.audit", "--max-lines=2")
	assert.Equal(t, 1, rep.FilesScanned)
	assert.True(t, hasRule(rep, "monolithic-file"))
}
