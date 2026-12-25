// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package docx

import "unicode"

type tokKind int

const (
	tChar  tokKind = iota // a letter, a symbol
	tNum                  // digits and a decimal point
	tCmd                  // \name, or \ and one other character
	tOpen                 // {
	tClose                // }
	tSup                  // ^
	tSub                  // _
	tAmp                  // &
	tRow                  // \\
	tSpace                // white space (kept only in \text)
)

type token struct {
	kind tokKind
	s    string
}

var punctTokens = map[rune]tokKind{
	'{': tOpen,
	'}': tClose,
	'^': tSup,
	'_': tSub,
	'&': tAmp,
}

func tokenize(s string) []token {
	var out []token
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		c := r[i]
		var tok token
		switch {
		case c == '\\':
			tok, i = lexBackslash(r, i)
		case unicode.IsSpace(c):
			tok = token{tSpace, " "}
		case unicode.IsDigit(c):
			tok, i = lexNumber(r, i)
		default:
			if kind, ok := punctTokens[c]; ok {
				tok = token{kind, string(c)}
			} else {
				tok = token{tChar, string(c)}
			}
		}
		out = append(out, tok)
	}
	return out
}

func lexBackslash(r []rune, i int) (token, int) {
	if i+1 >= len(r) {
		return token{tChar, "\\"}, i
	}
	if r[i+1] == '\\' {
		return token{tRow, ""}, i + 1
	}
	j := i + 1
	if unicode.IsLetter(r[j]) {
		for j < len(r) && unicode.IsLetter(r[j]) {
			j++
		}
	} else {
		j++
	}
	return token{tCmd, string(r[i+1 : j])}, j - 1
}

func lexNumber(r []rune, i int) (token, int) {
	j := i
	for j < len(r) && (unicode.IsDigit(r[j]) || (r[j] == '.' && j+1 < len(r) && unicode.IsDigit(r[j+1]))) {
		j++
	}
	return token{tNum, string(r[i:j])}, j - 1
}

var textCommands = map[string]mathStyle{
	"text":         {sty: "p", text: true},
	"textrm":       {sty: "p", text: true},
	"textnormal":   {sty: "p", text: true},
	"mbox":         {sty: "p", text: true},
	"textup":       {sty: "p", text: true},
	"textbf":       {sty: "b", text: true},
	"textit":       {sty: "i", text: true},
	"emph":         {sty: "i", text: true},
	"operatorname": {sty: "p"},
}

var ignoredCommands = map[string]bool{
	"displaystyle": true,
	"textstyle":    true,
	"scriptstyle":  true,
	"limits":       true,
	"nolimits":     true,
	"nonumber":     true,
	"notag":        true,
}

var eqArrayEnvs = map[string]bool{
	"aligned":  true,
	"align":    true,
	"gathered": true,
	"gather":   true,
	"split":    true,
	"alignat":  true,
	"eqnarray": true,
	"multline": true,
}

var envDelimiters = map[string][2]string{
	"pmatrix": {"(", ")"},
	"bmatrix": {"[", "]"},
	"Bmatrix": {"{", "}"},
	"vmatrix": {"|", "|"},
	"Vmatrix": {"‖", "‖"},
	"cases":   {"{", ""},
}

var fonts = map[string]mathStyle{
	"mathbf": {sty: "b"}, "boldsymbol": {sty: "bi"}, "bm": {sty: "bi"}, "mathrm": {sty: "p"}, "mathit": {sty: "i"},
	"mathcal": {scr: "script", sty: "p"}, "mathscr": {scr: "script", sty: "p"}, "mathbb": {scr: "double-struck", sty: "p"},
	"mathfrak": {scr: "fraktur", sty: "p"}, "mathsf": {scr: "sans-serif", sty: "p"}, "mathtt": {scr: "monospace", sty: "p"},
}

var accents = map[string]string{
	"hat": "̂", "widehat": "̂", "bar": "̅", "tilde": "̃", "widetilde": "̃", "vec": "⃗",
	"dot": "̇", "ddot": "̈", "check": "̌", "breve": "̆", "acute": "́", "grave": "̀",
}

var spaces = map[string]string{
	",": " ", ":": " ", ";": " ", "!": "", " ": " ", "quad": " ", "qquad": "  ", "enspace": " ",
}

var naryOps = map[string]string{
	"sum": "∑", "prod": "∏", "coprod": "∐", "int": "∫", "iint": "∬", "iiint": "∭", "oint": "∮",
	"bigcup": "⋃", "bigcap": "⋂", "bigoplus": "⨁", "bigotimes": "⨂", "bigvee": "⋁", "bigwedge": "⋀",
}

var limitFuncs = map[string]bool{"lim": true, "max": true, "min": true, "sup": true, "inf": true, "argmax": true, "argmin": true, "limsup": true, "liminf": true}

var funcs = map[string]bool{
	"sin": true, "cos": true, "tan": true, "cot": true, "sec": true, "csc": true, "arcsin": true, "arccos": true, "arctan": true,
	"sinh": true, "cosh": true, "tanh": true, "log": true, "ln": true, "lg": true, "exp": true, "det": true, "dim": true,
	"ker": true, "deg": true, "gcd": true, "hom": true, "arg": true, "Pr": true, "tr": true, "rank": true, "diag": true,
}

var delimiters = map[string]string{
	"{": "{", "}": "}", "langle": "⟨", "rangle": "⟩", "lvert": "|", "rvert": "|", "lVert": "‖", "rVert": "‖", "|": "‖",
	"lfloor": "⌊", "rfloor": "⌋", "lceil": "⌈", "rceil": "⌉", "vert": "|", "Vert": "‖",
}

var symbols = map[string]string{
	// Greek
	"alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ", "epsilon": "ϵ", "varepsilon": "ε", "zeta": "ζ", "eta": "η",
	"theta": "θ", "vartheta": "ϑ", "iota": "ι", "kappa": "κ", "lambda": "λ", "mu": "μ", "nu": "ν", "xi": "ξ", "pi": "π",
	"varpi": "ϖ", "rho": "ρ", "varrho": "ϱ", "sigma": "σ", "varsigma": "ς", "tau": "τ", "upsilon": "υ", "phi": "ϕ",
	"varphi": "φ", "chi": "χ", "psi": "ψ", "omega": "ω", "Gamma": "Γ", "Delta": "Δ", "Theta": "Θ", "Lambda": "Λ",
	"Xi": "Ξ", "Pi": "Π", "Sigma": "Σ", "Upsilon": "Υ", "Phi": "Φ", "Psi": "Ψ", "Omega": "Ω",
	// operators and relations
	"pm": "±", "mp": "∓", "times": "×", "div": "÷", "cdot": "⋅", "ast": "∗", "star": "⋆", "circ": "∘", "bullet": "∙",
	"oplus": "⊕", "otimes": "⊗", "le": "≤", "leq": "≤", "ge": "≥", "geq": "≥", "neq": "≠", "ne": "≠", "approx": "≈",
	"equiv": "≡", "sim": "∼", "simeq": "≃", "cong": "≅", "propto": "∝", "ll": "≪", "gg": "≫", "in": "∈", "notin": "∉",
	"ni": "∋", "subset": "⊂", "supset": "⊃", "subseteq": "⊆", "supseteq": "⊇", "cup": "∪", "cap": "∩", "setminus": "∖",
	"wedge": "∧", "land": "∧", "vee": "∨", "lor": "∨", "neg": "¬", "lnot": "¬", "forall": "∀", "exists": "∃",
	"mid": "∣", "parallel": "∥", "perp": "⊥", "models": "⊨", "vdash": "⊢",
	// arrows
	"to": "→", "rightarrow": "→", "leftarrow": "←", "gets": "←", "leftrightarrow": "↔", "Rightarrow": "⇒",
	"Leftarrow": "⇐", "Leftrightarrow": "⇔", "implies": "⟹", "iff": "⟺", "mapsto": "↦", "uparrow": "↑",
	"downarrow": "↓", "longrightarrow": "⟶", "longleftarrow": "⟵",
	// misc
	"infty": "∞", "partial": "∂", "nabla": "∇", "emptyset": "∅", "varnothing": "∅", "ell": "ℓ", "hbar": "ℏ",
	"Re": "ℜ", "Im": "ℑ", "aleph": "ℵ", "angle": "∠", "degree": "°", "prime": "′", "dots": "…", "ldots": "…",
	"cdots": "⋯", "vdots": "⋮", "ddots": "⋱", "therefore": "∴", "because": "∵", "top": "⊤", "bot": "⊥",
	"langle": "⟨", "rangle": "⟩", "lfloor": "⌊", "rfloor": "⌋", "lceil": "⌈", "rceil": "⌉",
	"{": "{", "}": "}", "%": "%", "$": "$", "&": "&", "#": "#", "_": "_", "|": "‖",
}
