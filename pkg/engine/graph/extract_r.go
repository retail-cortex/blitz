// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package graph

import (
	"path"
	"regexp"
	"strings"
)

var (
	rPkgNameRe       = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9.]*$`)
	rIdentRe         = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9._]*|\.[A-Za-z_][A-Za-z0-9._]*)$`)
	rFuncRe          = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9._]*|\.[A-Za-z_][A-Za-z0-9._]*)\s*(?:<-|=)\s*(?:function\s*\(|\\\s*\()`)
	rClassRe         = regexp.MustCompile(`\b(?:(?:methods|R6|S7)::)?(?:setClass|R6Class|new_class)\s*\(\s*(?:(?:Class|classname|name)\s*=\s*)?["']([A-Za-z][A-Za-z0-9._]*)["']`)
	rLibCallRe       = regexp.MustCompile(`\b(?:base::)?(?:library|require|requireNamespace)\s*\(([^)]*)\)`)
	rNamespaceCallRe = regexp.MustCompile(`\b([A-Za-z][A-Za-z0-9.]*):::?(?:[A-Za-z_.][A-Za-z0-9_.]*|` + "`[^`]+`" + `)`)
	rSourceRe        = regexp.MustCompile(`\b(?:base::)?(?:sys\.)?source\s*\(\s*(?:file\s*=\s*)?["']([^"']+)["']`)
	rBoxUseStartRe   = regexp.MustCompile(`\bbox::use\s*\(`)
	rChunkFenceRe    = regexp.MustCompile("^(`{3,})\\s*(.*)$")
	rChunkInfoRe     = regexp.MustCompile(`(?i)^(?:\{\s*r(?:\s|,|\}|$)|r(?:\s|$))`)

	rIgnoredLibTokens = map[string]bool{
		"TRUE":            true,
		"FALSE":           true,
		"T":               true,
		"F":               true,
		"NULL":            true,
		"NA":              true,
		"character.only":  true,
		"quietly":         true,
		"warn.conflicts":  true,
		"logical.return":  true,
		"pos":             true,
		"lib.loc":         true,
		"verbose":         true,
		"mask.ok":         true,
		"exclude":         true,
		"include.only":    true,
		"attach.required": true,
		"help":            true,
	}

	rDescriptionDepFields = map[string]bool{
		"Depends":   true,
		"Imports":   true,
		"Suggests":  true,
		"LinkingTo": true,
	}
)

type rExtractState struct {
	doc             DocInput
	fileID          string
	dir             string
	nodes           []Node
	edges           []Edge
	seenEdges       map[string]bool
	seenTargetNodes map[string]bool
	seenSpecs       map[string]bool
	seenSyms        map[string]bool
}

func (s *rExtractState) addPkgImport(pkg string) {
	addEdgeUnique(&s.edges, s.seenEdges, Edge{
		SourceID:   s.fileID,
		TargetID:   scopedID("pkg:", s.doc.RootDir, pkg),
		Relation:   RelImports,
		Confidence: ConfExtracted,
		Weight:     1.0,
		DocRef:     s.doc.Ref,
	})
}

func (s *rExtractState) addDefinedSymbol(name string, kind Kind, lineNo int) {
	symID := scopedID("sym:", s.doc.RootDir, name)
	if !s.seenSyms[symID] {
		s.seenSyms[symID] = true
		s.nodes = append(s.nodes, Node{
			ID:     symID,
			Label:  name,
			Kind:   kind,
			Source: s.doc.Source,
			Ref:    s.doc.Ref,
			Line:   lineNo,
		})
	}
	addEdgeUnique(&s.edges, s.seenEdges, Edge{
		SourceID:   s.fileID,
		TargetID:   symID,
		Relation:   RelDefines,
		Confidence: ConfExtracted,
		Weight:     1.0,
		DocRef:     s.doc.Ref,
	})
}

func (s *rExtractState) emitBoxBody(body string) {
	pkgs, relPaths := parseRBoxUseEntries(body)
	for _, pkg := range pkgs {
		s.addPkgImport(pkg)
	}
	for _, rel := range relPaths {
		if resolved, ok := resolveWorkspaceRef(s.doc.RootDir, s.dir, rel); ok {
			addFileTargetEdge(s.doc, s.fileID, resolved, RelImports, ConfExtracted, 1.0, s.seenEdges, s.seenTargetNodes, &s.nodes, &s.edges)
		}
	}
}

// extractR extracts R functions, S4/R6/S7 class definitions, library and
// namespace imports, box::use module imports, source() file imports, spec IDs,
// and relative workspace path references from R scripts and .Rprofile files.
func extractR(d DocInput) ([]Node, []Edge) {
	fileNode := baseFileNode(d)
	st := &rExtractState{
		doc:             d,
		fileID:          fileNode.ID,
		dir:             docRelDir(d),
		nodes:           []Node{fileNode},
		seenEdges:       make(map[string]bool),
		seenTargetNodes: make(map[string]bool),
		seenSpecs:       make(map[string]bool),
		seenSyms:        make(map[string]bool),
	}

	inBoxUse := false
	boxDepth := 0
	var boxBuf strings.Builder

	for i, raw := range strings.Split(d.Text, "\n") {
		if len(raw) > maxRegexLineBytes {
			continue
		}
		lineNo := i + 1
		extractSpecIDsFromLine(d, st.fileID, raw, st.seenSpecs, &st.nodes, &st.edges)

		code := strings.TrimSpace(stripRComment(raw))
		if code == "" {
			continue
		}

		extractPathRefsFromLine(d, st.fileID, code, RelReferences, st.seenEdges, st.seenTargetNodes, &st.nodes, &st.edges)

		if inBoxUse {
			var done bool
			boxDepth, done = appendParenBody(&boxBuf, code, boxDepth)
			if done {
				st.emitBoxBody(boxBuf.String())
				boxBuf.Reset()
				inBoxUse = false
			}
		} else if loc := rBoxUseStartRe.FindStringIndex(code); loc != nil {
			var done bool
			boxBuf.Reset()
			boxDepth, done = appendParenBody(&boxBuf, code[loc[1]:], 1)
			if done {
				st.emitBoxBody(boxBuf.String())
				boxBuf.Reset()
			} else {
				inBoxUse = true
			}
		}

		for _, m := range rSourceRe.FindAllStringSubmatch(code, -1) {
			if resolved, ok := resolveWorkspaceRef(d.RootDir, st.dir, m[1]); ok {
				addFileTargetEdge(d, st.fileID, resolved, RelImports, ConfExtracted, 1.0, st.seenEdges, st.seenTargetNodes, &st.nodes, &st.edges)
			}
		}
		for _, pkg := range extractRLibraryPackages(code) {
			st.addPkgImport(pkg)
		}
		for _, m := range rNamespaceCallRe.FindAllStringSubmatch(stripRQuotedStrings(code), -1) {
			st.addPkgImport(m[1])
		}

		if m := rClassRe.FindStringSubmatch(code); m != nil {
			st.addDefinedSymbol(m[1], KindType, lineNo)
		} else if m := rFuncRe.FindStringSubmatch(code); m != nil {
			st.addDefinedSymbol(m[1], KindFunc, lineNo)
		}
	}

	return st.nodes, st.edges
}

// extractRDescription parses an R package DESCRIPTION file in Debian Control
// Format (DCF), emitting a KindPackage node for Package: and RelImports edges
// for packages declared under Depends, Imports, Suggests, and LinkingTo.
func extractRDescription(d DocInput) ([]Node, []Edge) {
	fileNode := baseFileNode(d)
	nodes := []Node{fileNode}
	var edges []Edge

	fields := parseDCF(d.Text)
	var pkgName string
	var pkgLine int
	for _, f := range fields {
		if f.key == "Package" {
			pkgName = strings.TrimSpace(f.value)
			pkgLine = f.line
			break
		}
	}
	if pkgName == "" {
		return nodes, edges
	}

	pkgID := scopedID("pkg:", d.RootDir, pkgName)
	nodes = append(nodes, Node{
		ID:     pkgID,
		Label:  pkgName,
		Kind:   KindPackage,
		Source: d.Source,
		Ref:    d.Ref,
		Line:   pkgLine,
	})
	edges = append(edges, Edge{
		SourceID:   pkgID,
		TargetID:   fileNode.ID,
		Relation:   RelDefines,
		Confidence: ConfExtracted,
		Weight:     1.0,
		DocRef:     d.Ref,
	})

	seenEdges := make(map[string]bool)
	for _, f := range fields {
		if !rDescriptionDepFields[f.key] {
			continue
		}
		for _, rawEntry := range strings.Split(f.value, ",") {
			entry, _, _ := strings.Cut(rawEntry, "(")
			dep := strings.TrimSpace(entry)
			if dep == "" || dep == "R" || dep == pkgName || !rPkgNameRe.MatchString(dep) {
				continue
			}
			addEdgeUnique(&edges, seenEdges, Edge{
				SourceID:   fileNode.ID,
				TargetID:   scopedID("pkg:", d.RootDir, dep),
				Relation:   RelImports,
				Confidence: ConfExtracted,
				Weight:     1.0,
				DocRef:     d.Ref,
			})
		}
	}

	return nodes, edges
}

// extractRNamespace parses an R package NAMESPACE file, emitting RelImports
// edges for import() and importFrom() directives and RelReferences edges for
// export() directives.
func extractRNamespace(d DocInput) ([]Node, []Edge) {
	fileNode := baseFileNode(d)
	nodes := []Node{fileNode}
	var edges []Edge
	seenEdges := make(map[string]bool)

	var cleaned strings.Builder
	for _, raw := range strings.Split(d.Text, "\n") {
		if len(raw) > maxRegexLineBytes {
			continue
		}
		if code := strings.TrimSpace(stripRComment(raw)); code != "" {
			cleaned.WriteString(code)
			cleaned.WriteByte('\n')
		}
	}

	for _, dir := range scanRNamespaceDirectives(cleaned.String()) {
		emitRNamespaceDirective(d, fileNode.ID, dir, seenEdges, &edges)
	}

	return nodes, edges
}

func emitRNamespaceDirective(d DocInput, fileID string, dir rDirective, seenEdges map[string]bool, edges *[]Edge) {
	args := splitTopLevelComma(dir.args)
	switch dir.name {
	case "import":
		for _, arg := range args {
			if strings.ContainsRune(arg, '=') {
				continue
			}
			if pkg, _ := unquoteRToken(arg); rPkgNameRe.MatchString(pkg) {
				addEdgeUnique(edges, seenEdges, Edge{
					SourceID:   fileID,
					TargetID:   scopedID("pkg:", d.RootDir, pkg),
					Relation:   RelImports,
					Confidence: ConfExtracted,
					Weight:     1.0,
					DocRef:     d.Ref,
				})
			}
		}
	case "importFrom", "importClassesFrom", "importMethodsFrom":
		if len(args) > 0 {
			if pkg, _ := unquoteRToken(args[0]); rPkgNameRe.MatchString(pkg) {
				addEdgeUnique(edges, seenEdges, Edge{
					SourceID:   fileID,
					TargetID:   scopedID("pkg:", d.RootDir, pkg),
					Relation:   RelImports,
					Confidence: ConfExtracted,
					Weight:     1.0,
					DocRef:     d.Ref,
				})
			}
		}
	case "export":
		for _, arg := range args {
			if strings.ContainsRune(arg, '=') {
				continue
			}
			if sym, _ := unquoteRToken(arg); rIdentRe.MatchString(sym) {
				addEdgeUnique(edges, seenEdges, Edge{
					SourceID:   fileID,
					TargetID:   scopedID("sym:", d.RootDir, sym),
					Relation:   RelReferences,
					Confidence: ConfExtracted,
					Weight:     1.0,
					DocRef:     d.Ref,
				})
			}
		}
	}
}

type rChunk struct {
	startLine int
	bodyLines []string
}

func extractRFencedChunks(text string) []rChunk {
	var chunks []rChunk
	var cur *rChunk
	inFence := false
	fenceLen := 0

	for i, raw := range strings.Split(text, "\n") {
		lineNo := i + 1
		trimmed := strings.TrimSpace(raw)
		if !inFence {
			if m := rChunkFenceRe.FindStringSubmatch(trimmed); m != nil {
				inFence = true
				fenceLen = len(m[1])
				if rChunkInfoRe.MatchString(strings.TrimSpace(m[2])) {
					cur = &rChunk{startLine: lineNo + 1}
				}
			}
			continue
		}
		if len(trimmed) >= fenceLen && strings.Trim(trimmed, "`") == "" {
			if cur != nil {
				chunks = append(chunks, *cur)
				cur = nil
			}
			inFence = false
			fenceLen = 0
			continue
		}
		if cur != nil {
			cur.bodyLines = append(cur.bodyLines, raw)
		}
	}
	if cur != nil {
		chunks = append(chunks, *cur)
	}
	return chunks
}

// extractRMarkdown combines Markdown structural extraction with fenced R code
// chunk extraction (```{r ...} and ```r), delegating chunk bodies to extractR
// with accurate 1-based line offsets.
func extractRMarkdown(d DocInput) ([]Node, []Edge) {
	nodes, edges := extractMarkdown(d)
	fileID := "file:" + d.Ref

	seenSpecs := make(map[string]bool)
	seenTargetNodes := make(map[string]bool)
	seenSyms := make(map[string]bool)
	seenEdges := make(map[string]bool)
	for _, n := range nodes {
		if n.ID == fileID {
			continue
		}
		switch n.Kind {
		case KindSpec:
			seenSpecs[n.Label] = true
		case KindFile:
			seenTargetNodes[n.ID] = true
		default:
			seenSyms[n.ID] = true
		}
	}
	for _, e := range edges {
		seenEdges[e.SourceID+"->"+string(e.Relation)+"->"+e.TargetID] = true
	}

	for _, ch := range extractRFencedChunks(d.Text) {
		body := strings.Join(ch.bodyLines, "\n")
		if strings.TrimSpace(body) == "" {
			continue
		}
		subNodes, subEdges := extractR(DocInput{
			Source:  d.Source,
			Ref:     d.Ref,
			RootDir: d.RootDir,
			RelPath: d.RelPath,
			Text:    body,
		})
		for _, n := range subNodes {
			if n.ID == fileID {
				continue
			}
			switch n.Kind {
			case KindSpec:
				if seenSpecs[n.Label] {
					continue
				}
				seenSpecs[n.Label] = true
			case KindFile:
				if seenTargetNodes[n.ID] {
					continue
				}
				seenTargetNodes[n.ID] = true
			default:
				if n.Line > 0 {
					n.Line += ch.startLine - 1
				}
				if seenSyms[n.ID] {
					continue
				}
				seenSyms[n.ID] = true
			}
			nodes = append(nodes, n)
		}
		for _, e := range subEdges {
			addEdgeUnique(&edges, seenEdges, e)
		}
	}

	return nodes, edges
}

type dcfField struct {
	key   string
	value string
	line  int
}

func parseDCF(text string) []dcfField {
	var fields []dcfField
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, "\r")
		if len(line) > maxRegexLineBytes || strings.TrimSpace(line) == "" {
			continue
		}
		if (line[0] == ' ' || line[0] == '\t') && len(fields) > 0 {
			cont := strings.TrimSpace(line)
			if fields[len(fields)-1].value != "" {
				fields[len(fields)-1].value += " " + cont
			} else {
				fields[len(fields)-1].value = cont
			}
			continue
		}
		if idx := strings.IndexByte(line, ':'); idx > 0 {
			fields = append(fields, dcfField{
				key:   strings.TrimSpace(line[:idx]),
				value: strings.TrimSpace(line[idx+1:]),
				line:  i + 1,
			})
		}
	}
	return fields
}

type rDirective struct {
	name string
	args string
}

// rQuoteState tracks single- and double-quoted string state with backslash
// escapes while scanning R source text.
type rQuoteState struct {
	quote   byte
	escaped bool
}

// step advances quote state for ch and reports whether ch is inside a quoted
// string (including opening and closing quote delimiters).
func (q *rQuoteState) step(ch byte) bool {
	if q.quote != 0 {
		if q.escaped {
			q.escaped = false
		} else if ch == '\\' {
			q.escaped = true
		} else if ch == q.quote {
			q.quote = 0
		}
		return true
	}
	if ch == '"' || ch == '\'' {
		q.quote = ch
		return true
	}
	return false
}

func scanRNamespaceDirectives(src string) []rDirective {
	var out []rDirective
	n := len(src)
	i := 0
	for i < n {
		if !isRIdentStart(src[i]) {
			i++
			continue
		}
		start := i
		for i < n && (isRIdentStart(src[i]) || (src[i] >= '0' && src[i] <= '9') || src[i] == '.') {
			i++
		}
		name := src[start:i]
		for i < n && (src[i] == ' ' || src[i] == '\t') {
			i++
		}
		if i >= n || src[i] != '(' {
			continue
		}
		i++ // consume '('
		argStart := i
		depth := 1
		var qs rQuoteState
		for i < n && depth > 0 {
			ch := src[i]
			if !qs.step(ch) {
				if ch == '(' {
					depth++
				} else if ch == ')' {
					depth--
				}
			}
			i++
		}
		if depth == 0 {
			out = append(out, rDirective{name: name, args: src[argStart : i-1]})
		}
	}
	return out
}

func isRIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func extractRLibraryPackages(line string) []string {
	var pkgs []string
	for _, m := range rLibCallRe.FindAllStringSubmatch(line, -1) {
		pkg := parseRLibraryArgList(m[1])
		if pkg != "" {
			pkgs = append(pkgs, pkg)
		}
	}
	return pkgs
}

func parseRLibraryArgList(argList string) string {
	charOnly := false
	var pkgToken string
	var hasNamedPkg bool
	for _, arg := range splitTopLevelComma(argList) {
		if k, v, ok := strings.Cut(arg, "="); ok {
			key := strings.TrimSpace(k)
			val := strings.TrimSpace(v)
			if key == "character.only" && (val == "TRUE" || val == "T") {
				charOnly = true
			} else if key == "package" {
				pkgToken = val
				hasNamedPkg = true
			}
			continue
		}
		if !hasNamedPkg && pkgToken == "" {
			pkgToken = strings.TrimSpace(arg)
		}
	}
	if pkgToken == "" {
		return ""
	}
	pkg, quoted := unquoteRToken(pkgToken)
	if (!quoted && charOnly) || rIgnoredLibTokens[pkg] || !rPkgNameRe.MatchString(pkg) {
		return ""
	}
	return pkg
}

func parseRBoxUseEntries(body string) (pkgs []string, relPaths []string) {
	for _, entry := range splitTopLevelComma(body) {
		item := strings.TrimSpace(entry)
		bracketIdx := strings.IndexByte(item, '[')
		if eqIdx := strings.IndexByte(item, '='); eqIdx >= 0 && (bracketIdx < 0 || eqIdx < bracketIdx) {
			item = strings.TrimSpace(item[eqIdx+1:])
		}
		if idx := strings.IndexByte(item, '['); idx >= 0 {
			item = strings.TrimSpace(item[:idx])
		}
		if strings.HasPrefix(item, "./") || strings.HasPrefix(item, "../") {
			if path.Ext(item) == "" {
				item += ".R"
			}
			relPaths = append(relPaths, item)
			continue
		}
		if slash := strings.IndexByte(item, '/'); slash > 0 {
			item = item[:slash]
		}
		if rPkgNameRe.MatchString(item) {
			pkgs = append(pkgs, item)
		}
	}
	return pkgs, relPaths
}

func appendParenBody(buf *strings.Builder, s string, depth int) (int, bool) {
	var qs rQuoteState
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !qs.step(ch) {
			if ch == '(' {
				depth++
			} else if ch == ')' {
				depth--
				if depth == 0 {
					return 0, true
				}
			}
		}
		buf.WriteByte(ch)
	}
	buf.WriteByte(' ')
	return depth, false
}

func splitTopLevelComma(s string) []string {
	var out []string
	var qs rQuoteState
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if qs.step(ch) {
			continue
		}
		switch ch {
		case '(', '[':
			depth++
		case ')', ']':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				if part := strings.TrimSpace(s[start:i]); part != "" {
					out = append(out, part)
				}
				start = i + 1
			}
		}
	}
	if part := strings.TrimSpace(s[start:]); part != "" {
		out = append(out, part)
	}
	return out
}

func unquoteRToken(tok string) (string, bool) {
	tok = strings.TrimSpace(tok)
	if len(tok) >= 2 && ((tok[0] == '"' && tok[len(tok)-1] == '"') || (tok[0] == '\'' && tok[len(tok)-1] == '\'')) {
		return strings.TrimSpace(tok[1 : len(tok)-1]), true
	}
	return tok, false
}

func stripRComment(line string) string {
	var qs rQuoteState
	for i := 0; i < len(line); i++ {
		if !qs.step(line[i]) && line[i] == '#' {
			return line[:i]
		}
	}
	return line
}

func stripRQuotedStrings(line string) string {
	var b strings.Builder
	b.Grow(len(line))
	var qs rQuoteState
	for i := 0; i < len(line); i++ {
		ch := line[i]
		wasQuoted := qs.quote != 0
		inQuote := qs.step(ch)
		if !inQuote || (!wasQuoted && qs.quote != 0) || (wasQuoted && qs.quote == 0) {
			b.WriteByte(ch)
		}
	}
	return b.String()
}

func addEdgeUnique(edges *[]Edge, seen map[string]bool, e Edge) {
	key := e.SourceID + "->" + string(e.Relation) + "->" + e.TargetID
	if !seen[key] {
		seen[key] = true
		*edges = append(*edges, e)
	}
}
