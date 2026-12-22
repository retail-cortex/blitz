// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package docx

import (
	"strings"
	"testing"
	"time"
)

// Math that's malformed or odd ends, whatever it is: a stray &, \\,
// \right, \end, an unclosed group or environment, nothing after ^.
func TestMathAlwaysEnds(t *testing.T) {
	for _, m := range []string{
		`$a & b$`, `$\\$`, `$a \\ b$`, `$\right)$`, `$\end{x}$`, `$\end$`, `$}$`, `$}}}$`,
		`$\left($`, `$\left(\right$`, `$x^$`, `$x_$`, `$x^{$`, `$\frac$`, `$\frac{a}$`, `$\sqrt[$`,
		`$\begin{array}$`, `$\begin{matrix} a & b \\ c$`, `$\begin{aligned}$`, `$\sum_$`, `$\lim$`,
		`$$\begin{cases} a & \end{cases}$$`, `$''''$`, `$\limits$`, `$` + strings.Repeat("{", 500) + `$`,
		`$\operatorname$`, `$\text{$`, `$\mathbb$`, `$\overset$`, `$\binom{a}$`, `$\hat$`, `$\\\\&&&$`,
	} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = Render([]byte(m), Options{})
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("Render didn't end for %q", m)
		}
	}
}
