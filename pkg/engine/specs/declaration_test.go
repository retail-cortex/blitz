// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package specs

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The declaration a requirement's evidence sits in, by language (SDD-20).
func TestDeclaration(t *testing.T) {
	goSrc := "package cart\n\n// Pay takes a payment (ORD-01).\n// It fails over 30 s.\nfunc (c *Cart) Pay(ctx context.Context) error {\n\t// ORD-02: queue it.\n\treturn nil\n}\n\ntype Queue struct{}\n"
	for _, tc := range []struct {
		name, path, text string
		line             int
		want             Symbol
		ok               bool
	}{
		{"a comment documents what's below", "cart.go", goSrc, 3, Symbol{Name: "Pay", Path: "cart.go", Line: 5, Column: 16}, true},
		{"inside a body: the one above", "cart.go", goSrc, 6, Symbol{Name: "Pay", Path: "cart.go", Line: 5, Column: 16}, true},
		{"a type", "cart.go", goSrc, 10, Symbol{Name: "Queue", Path: "cart.go", Line: 10, Column: 6}, true},
		{"python", "app/orders.py", "class Orders:\n    # ORD-01\n    async def pay(self):\n        pass\n", 2, Symbol{Name: "pay", Path: "app/orders.py", Line: 3, Column: 15}, true},
		{"typescript arrow", "src/pay.ts", "export const pay = async (id: string): Promise<void> => {\n  // ORD-01\n};\n", 2, Symbol{Name: "pay", Path: "src/pay.ts", Line: 1, Column: 14}, true},
		{"typescript method, not an if", "src/cart.ts", "class Cart {\n  total(): number {\n    if (x) {\n      // ORD-01\n", 4, Symbol{Name: "total", Path: "src/cart.ts", Line: 2, Column: 3}, true},
		{"rust", "src/lib.rs", "pub fn pay() {\n    // ORD-01\n}\n", 2, Symbol{Name: "pay", Path: "src/lib.rs", Line: 1, Column: 8}, true},
		{"r arrow function from roxygen", "R/pay.R", "#' Pay order (ORD-01).\npay_order <- function(x) {\n  x\n}\n", 1, Symbol{Name: "pay_order", Path: "R/pay.R", Line: 2, Column: 1}, true},
		{"r equals function body", "R/pay.r", "fit.model = function(df) {\n  # ORD-02\n  df\n}\n", 2, Symbol{Name: "fit.model", Path: "R/pay.r", Line: 1, Column: 1}, true},
		{"r lambda function", "R/math.R", "add <- \\(x, y) {\n  # ORD-03\n  x + y\n}\n", 2, Symbol{Name: "add", Path: "R/math.R", Line: 1, Column: 1}, true},
		{"r setGeneric", "R/generics.R", "# ORD-04\nsetGeneric(\"checkout\", function(x) standardGeneric(\"checkout\"))\n", 1, Symbol{Name: "checkout", Path: "R/generics.R", Line: 2, Column: 13}, true},
		{"r setClass", "R/classes.R", "# ORD-05\nmethods::setClass(\"Order\", slots = c(id = \"character\"))\n", 1, Symbol{Name: "Order", Path: "R/classes.R", Line: 2, Column: 20}, true},
		{"r R6Class", "R/r6.R", "# ORD-06\nCart <- R6::R6Class(\"Cart\", public = list(\n  total = 0\n))\n", 1, Symbol{Name: "Cart", Path: "R/r6.R", Line: 2, Column: 22}, true},
		{"r R6Class method", "R/r6.R", "Cart <- R6::R6Class(\"Cart\", public = list(\n  # ORD-06\n  pay = function() NULL\n))\n", 2, Symbol{Name: "pay", Path: "R/r6.R", Line: 3, Column: 3}, true},
		{"r S7 new_class", "R/s7.R", "# ORD-07\nRange <- new_class('Range', properties = list())\n", 1, Symbol{Name: "Range", Path: "R/s7.R", Line: 2, Column: 21}, true},
		{"r .Rprofile", ".Rprofile", "# ORD-08\nsetup_env <- function() {}\n", 1, Symbol{Name: "setup_env", Path: ".Rprofile", Line: 2, Column: 1}, true},
		{"r commented class ignored", "R/pay.R", "# setClass(\"Fake\")\n# ORD-09\nx <- 1\n", 2, Symbol{}, false},
		{"a language it can't read", "notes.md", "# ORD-01", 1, Symbol{}, false},
		{"out of range", "cart.go", goSrc, 99, Symbol{}, false},
		{"nothing above", "cart.go", "// ORD-01\nvar x = 1\n", 1, Symbol{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Declaration(tc.path, tc.text, tc.line)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestUses(t *testing.T) {
	src := "func Pay() {}\nfunc main() {\n\tPay()\n\tPayLater()\n\tc.Pay(x)\n}\n"
	got := Uses("main.go", src, "Pay", 1)
	assert.Equal(t, []Evidence{{Path: "main.go", Line: 3, Kind: "code", Text: "Pay()"}, {Path: "main.go", Line: 5, Kind: "code", Text: "c.Pay(x)"}}, got, "not its declaration, not PayLater")
	assert.Nil(t, Uses("x.go", "nothing", "Pay", 0))
	assert.Equal(t, "test", Uses("main_test.go", "Pay()", "Pay", 0)[0].Kind)
}
