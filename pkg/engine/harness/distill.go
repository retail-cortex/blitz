// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package harness

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/retail-cortex/blitz/pkg/textutil"
)

// Target sections of .agents/EXPERIENCE.md for distilled knowledge proposals
// (Implements: MEM-02).
const (
	SectionThisProject = "this_project"
	SectionHowToWork   = "how_to_work"
)

const (
	maxDistilledItems     = 5
	maxDistilledItemChars = 300
	minContainTokens      = 4
	minOverlapTokens      = 3
	dedupOverlapThreshold = 0.80
	dedupJaccardThreshold = 0.70
)

// DistilledItem is one durable workspace fact, preference, or correction
// extracted from a conversation for human-gated review via /reflect
// (Implements: MEM-02).
type DistilledItem struct {
	Section string `json:"section"`
	Kind    string `json:"kind"`
	Text    string `json:"text"`
}

// ParseDistilled decodes the distiller model's JSON reply into normalized
// DistilledItem values, tolerating markdown fences or surrounding prose
// (Implements: MEM-02).
func ParseDistilled(reply string) ([]DistilledItem, error) {
	raw, err := unmarshalDistilled(reply)
	if err != nil {
		return nil, err
	}
	out := make([]DistilledItem, 0, min(len(raw), maxDistilledItems))
	for _, it := range raw {
		text := sanitizeDistilledText(it.Text)
		if text == "" {
			continue
		}
		out = append(out, DistilledItem{
			Section: normalizeSection(it.Section),
			Kind:    normalizeKind(it.Kind),
			Text:    text,
		})
		if len(out) == maxDistilledItems {
			break
		}
	}
	return out, nil
}

func unmarshalDistilled(reply string) ([]DistilledItem, error) {
	s := strings.TrimSpace(reply)
	objIdx, arrIdx := strings.IndexByte(s, '{'), strings.IndexByte(s, '[')
	if arrIdx >= 0 && (objIdx < 0 || arrIdx < objIdx) {
		if arr := extractJSONSpan(s, '[', ']'); arr != "" {
			var items []DistilledItem
			if err := json.Unmarshal([]byte(arr), &items); err == nil {
				return items, nil
			}
		}
	}
	if obj := extractJSONSpan(s, '{', '}'); obj != "" {
		var wrap struct {
			Items []DistilledItem `json:"items"`
		}
		if err := json.Unmarshal([]byte(obj), &wrap); err == nil && wrap.Items != nil {
			return wrap.Items, nil
		}
	}
	return nil, fmt.Errorf("distiller reply did not contain valid JSON items: %q", textutil.Ellipsize(s, 200))
}

func extractJSONSpan(s string, openCh, closeCh byte) string {
	start := strings.IndexByte(s, openCh)
	end := strings.LastIndexByte(s, closeCh)
	if start < 0 || end <= start {
		return ""
	}
	return s[start : end+1]
}

func sanitizeDistilledText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimLeft(s, "-*• ")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return textutil.Ellipsize(s, maxDistilledItemChars)
}

func normalizeSection(s string) string {
	v := strings.ToLower(strings.TrimSpace(s))
	v = strings.ReplaceAll(v, " ", "_")
	v = strings.ReplaceAll(v, "-", "_")
	if v == SectionHowToWork {
		return SectionHowToWork
	}
	return SectionThisProject
}

func normalizeKind(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "preference", "correction", "fact":
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return "fact"
	}
}

var experienceCitationRE = regexp.MustCompile(`\s*\(\d{4}-\d{2}-\d{2}[^)]*\)\s*$`)

// ExperienceEntries extracts bullet entries from .agents/EXPERIENCE.md across
// all sections, stripping bullet markers and trailing date/session citations
// for deduplication (Implements: MEM-02).
func ExperienceEntries(markdown string) []string {
	var out []string
	for _, line := range strings.Split(markdown, "\n") {
		t := strings.TrimSpace(line)
		var body string
		switch {
		case strings.HasPrefix(t, "- "):
			body = strings.TrimSpace(t[2:])
		case strings.HasPrefix(t, "* "):
			body = strings.TrimSpace(t[2:])
		default:
			continue
		}
		body = strings.TrimSpace(experienceCitationRE.ReplaceAllString(body, ""))
		if body != "" {
			out = append(out, body)
		}
	}
	return out
}

// ProposalEntryText extracts the core knowledge text from a formatted harness
// proposal string (stripping the action/target prefix and trailing evidence)
// so new candidates deduplicate cleanly against pending proposals
// (Implements: MEM-02).
func ProposalEntryText(proposal string) string {
	s := strings.TrimSpace(proposal)
	if i := strings.Index(s, " — "); i > 0 {
		s = strings.TrimSpace(s[:i])
	} else if i := strings.Index(s, " -- "); i > 0 {
		s = strings.TrimSpace(s[:i])
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "add ") || strings.HasPrefix(lower, "update ") || strings.HasPrefix(lower, "retire ") {
		if _, after, ok := strings.Cut(s, ": "); ok {
			s = strings.TrimSpace(after)
		}
	}
	return s
}

// FormatDistilledProposal renders item in the human-gated harness proposal
// format consumed by /reflect without touching .agents/EXPERIENCE.md on disk
// (Implements: MEM-02).
func FormatDistilledProposal(item DistilledItem, sessionTitle string, at time.Time) string {
	section := "This project"
	if normalizeSection(item.Section) == SectionHowToWork {
		section = "How to work"
	}
	date := at.Format(time.DateOnly)
	title := strings.Join(strings.Fields(sessionTitle), " ")
	evidence := "distilled on " + date
	if title != "" {
		evidence = fmt.Sprintf("distilled from session %q (%s)", textutil.Ellipsize(title, 80), date)
	}
	return fmt.Sprintf("add .agents/EXPERIENCE.md (%s): %s — %s", section, sanitizeDistilledText(item.Text), evidence)
}

// DeduplicateDistilled filters out items that duplicate existing remember
// notes, .agents/EXPERIENCE.md entries, pending harness proposals, or earlier
// items in the same batch (Implements: MEM-02).
func DeduplicateDistilled(items []DistilledItem, existingNotes, existingExperience, existingProposals []string) []DistilledItem {
	known := make([]normalizedKnowledge, 0, len(existingNotes)+len(existingExperience)+len(existingProposals)+len(items))
	for _, s := range existingNotes {
		known = appendNormalized(known, stripNoteKindPrefix(s))
	}
	for _, s := range existingExperience {
		known = appendNormalized(known, s)
	}
	for _, s := range existingProposals {
		known = appendNormalized(known, ProposalEntryText(s))
	}
	out := make([]DistilledItem, 0, len(items))
	for _, item := range items {
		cand := buildNormalized(item.Text)
		if cand.norm == "" || isDuplicateKnowledge(cand, known) {
			continue
		}
		known = append(known, cand)
		out = append(out, item)
	}
	return out
}

// MergeProposals appends additions to existing while deduplicating against
// existing entries and capping the resulting slice at maxTotal (<= 0 means
// uncapped). It returns the merged slice and the number of newly added items
// (Implements: MEM-02).
func MergeProposals(existing, additions []string, maxTotal int) ([]string, int) {
	known := make([]normalizedKnowledge, 0, len(existing)+len(additions))
	out := make([]string, 0, len(existing)+len(additions))
	for _, p := range existing {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, p)
		known = appendNormalized(known, ProposalEntryText(p))
	}
	added := 0
	for _, p := range additions {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if maxTotal > 0 && len(out) >= maxTotal {
			break
		}
		cand := buildNormalized(ProposalEntryText(p))
		if cand.norm == "" || isDuplicateKnowledge(cand, known) {
			continue
		}
		known = append(known, cand)
		out = append(out, p)
		added++
	}
	return out, added
}

type normalizedKnowledge struct {
	norm   string
	tokens map[string]struct{}
	neg    bool
}

var (
	distillStopWords = map[string]struct{}{
		"a": {}, "an": {}, "the": {}, "to": {}, "of": {}, "in": {}, "on": {},
		"for": {}, "with": {}, "by": {}, "at": {}, "as": {}, "is": {}, "are": {},
		"was": {}, "were": {}, "be": {}, "been": {}, "that": {}, "this": {},
		"these": {}, "those": {}, "it": {}, "its": {}, "and": {}, "or": {},
		"from": {}, "into": {}, "use": {}, "using": {}, "used": {}, "always": {},
		"prefer": {}, "instead": {}, "when": {}, "while": {}, "all": {},
		"every": {}, "our": {}, "your": {}, "their": {}, "here": {}, "there": {},
	}
	distillNegations = map[string]struct{}{
		"no": {}, "not": {}, "never": {}, "dont": {}, "cannot": {}, "cant": {},
		"without": {}, "avoid": {},
	}
)

func stripNoteKindPrefix(s string) string {
	s = strings.TrimSpace(s)
	for _, p := range []string{"(fact) ", "(preference) ", "(correction) "} {
		if strings.HasPrefix(strings.ToLower(s), p) {
			return strings.TrimSpace(s[len(p):])
		}
	}
	return s
}

func appendNormalized(dst []normalizedKnowledge, s string) []normalizedKnowledge {
	nk := buildNormalized(s)
	if nk.norm != "" {
		dst = append(dst, nk)
	}
	return dst
}

func buildNormalized(s string) normalizedKnowledge {
	cleaned := strings.NewReplacer("’", "'", "`", " ", "\"", " ", "“", " ", "”", " ").Replace(strings.ToLower(s))
	cleaned = strings.ReplaceAll(cleaned, "'", "")
	rawTokens := strings.FieldsFunc(cleaned, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(rawTokens) == 0 {
		return normalizedKnowledge{}
	}
	norm := strings.Join(rawTokens, " ")
	tokens := make(map[string]struct{}, len(rawTokens))
	neg := false
	for _, tok := range rawTokens {
		if _, ok := distillNegations[tok]; ok {
			neg = true
		}
		if len(tok) < 2 {
			continue
		}
		if _, stop := distillStopWords[tok]; stop {
			continue
		}
		tokens[tok] = struct{}{}
	}
	return normalizedKnowledge{norm: norm, tokens: tokens, neg: neg}
}

func isDuplicateKnowledge(cand normalizedKnowledge, known []normalizedKnowledge) bool {
	for _, k := range known {
		if knowledgeMatches(cand, k) {
			return true
		}
	}
	return false
}

func knowledgeMatches(a, b normalizedKnowledge) bool {
	if a.norm == b.norm {
		return true
	}
	if a.neg != b.neg {
		return false
	}
	minLen := min(len(a.tokens), len(b.tokens))
	if minLen >= minContainTokens && (strings.Contains(a.norm, b.norm) || strings.Contains(b.norm, a.norm)) {
		return true
	}
	shared := sharedTokenCount(a.tokens, b.tokens)
	if shared == 0 {
		return false
	}
	union := len(a.tokens) + len(b.tokens) - shared
	if float64(shared)/float64(union) >= dedupJaccardThreshold {
		return true
	}
	return minLen >= minOverlapTokens && float64(shared)/float64(minLen) >= dedupOverlapThreshold
}

func sharedTokenCount(a, b map[string]struct{}) int {
	shared := 0
	for tok := range a {
		if _, ok := b[tok]; ok {
			shared++
		}
	}
	return shared
}
