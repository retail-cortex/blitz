// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package skills

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

func decodeToolRequirements(n *yaml.Node) ([]ToolRequirement, bool) {
	if n.Kind != yaml.SequenceNode {
		return nil, false
	}
	out := make([]ToolRequirement, 0, len(n.Content))
	allOK := true
	for _, elem := range n.Content {
		elem = derefSkillNode(elem)
		if isSkillNullNode(elem) {
			allOK = false
			continue
		}
		switch elem.Kind {
		case yaml.ScalarNode:
			out = append(out, ToolRequirement{Name: elem.Value})
		case yaml.MappingNode:
			req, ok := decodeToolRequirementMapping(elem)
			out = append(out, req)
			if !ok {
				allOK = false
			}
		default:
			allOK = false
		}
	}
	return out, allOK
}

func decodeToolRequirementMapping(n *yaml.Node) (ToolRequirement, bool) {
	var req ToolRequirement
	allOK := true
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i].Value
		v := derefSkillNode(n.Content[i+1])
		if isSkillNullNode(v) {
			continue
		}
		switch k {
		case "name":
			if v.Kind == yaml.ScalarNode {
				req.Name = v.Value
			} else {
				allOK = false
			}
		case "description":
			if v.Kind == yaml.ScalarNode {
				req.Description = v.Value
			} else {
				allOK = false
			}
		case "scopes":
			scopes, ok := decodeStringListOrCSV(v)
			req.Scopes = scopes
			if !ok {
				allOK = false
			}
		}
	}
	return req, allOK
}

func decodeExecutionHints(n *yaml.Node) (*ExecutionHints, []string, []string) {
	if n.Kind != yaml.MappingNode {
		// Fail safe to mandatory human approval and record a problem so scripts
		// are blocked while the core skill still loads (Implements: SK-10a, SK-97).
		return &ExecutionHints{
				HITLTier:              Tier3MandatoryApproval,
				RequiresHumanApproval: true,
			},
			[]string{unsupportedSkillField("execution_hints")},
			[]string{"execution_hints: must be a mapping"}
	}
	h := &ExecutionHints{}
	var ignored, problems []string
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i].Value
		v := derefSkillNode(n.Content[i+1])
		if !knownHintsKeys[k] {
			problems = append(problems, fmt.Sprintf("execution_hints: unknown key %q%s", k, didYouMean(k, knownHintsKeys)))
			continue
		}
		if isSkillNullNode(v) {
			continue
		}
		if fn, ok := executionHintDecoders[k]; ok {
			fn(h, v, &ignored, &problems)
		}
	}
	return h, ignored, problems
}

var executionHintDecoders = map[string]func(*ExecutionHints, *yaml.Node, *[]string, *[]string){
	"preferred_model": func(h *ExecutionHints, val *yaml.Node, ignored, _ *[]string) {
		if val.Kind == yaml.ScalarNode {
			h.PreferredModel = val.Value
			return
		}
		*ignored = append(*ignored, unsupportedSkillField("execution_hints.preferred_model"))
	},
	"requires_human_approval": func(h *ExecutionHints, val *yaml.Node, _, problems *[]string) {
		if b, ok := decodeSkillBool(val); ok {
			h.RequiresHumanApproval = b
			return
		}
		h.RequiresHumanApproval = true
		*problems = append(*problems, "execution_hints: requires_human_approval must be a boolean")
	},
	"environment_variables": func(h *ExecutionHints, val *yaml.Node, ignored, _ *[]string) {
		vars, ok := decodeStringListOrCSV(val)
		h.EnvironmentVariables = vars
		if !ok {
			*ignored = append(*ignored, unsupportedSkillField("execution_hints.environment_variables"))
		}
	},
	"timeout_seconds": func(h *ExecutionHints, val *yaml.Node, ignored, _ *[]string) {
		if secs, ok := decodeSkillInt(val); ok {
			h.TimeoutSeconds = secs
			return
		}
		*ignored = append(*ignored, unsupportedSkillField("execution_hints.timeout_seconds"))
	},
	"custom_hints": func(h *ExecutionHints, val *yaml.Node, ignored, _ *[]string) {
		m, ign := decodeStringMap(val, "execution_hints.custom_hints")
		h.CustomHints = m
		*ignored = append(*ignored, ign...)
	},
	"hitl_tier": func(h *ExecutionHints, val *yaml.Node, _, problems *[]string) {
		var tier HITLTier
		if err := tier.UnmarshalYAML(val); err != nil {
			// Fail safe to Tier 3 and record a problem so scripts cannot run without approval.
			h.HITLTier = Tier3MandatoryApproval
			*problems = append(*problems, fmt.Sprintf("execution_hints: hitl_tier: %v", err))
			return
		}
		h.HITLTier = tier
	},
	"allow_hitl_bypass": func(h *ExecutionHints, val *yaml.Node, ignored, _ *[]string) {
		if b, ok := decodeSkillBool(val); ok {
			h.AllowHITLBypass = b
			return
		}
		*ignored = append(*ignored, unsupportedSkillField("execution_hints.allow_hitl_bypass"))
	},
	"writes_workspace": func(h *ExecutionHints, val *yaml.Node, ignored, _ *[]string) {
		if b, ok := decodeSkillBool(val); ok {
			h.WritesWorkspace = b
			return
		}
		*ignored = append(*ignored, unsupportedSkillField("execution_hints.writes_workspace"))
	},
}

func decodeCompiledReference(n *yaml.Node) (*CompiledReference, []string, []string) {
	if n.Kind != yaml.MappingNode {
		// Fail safe to Tier 3 mandatory approval and record a problem so scripts
		// are blocked while the core skill still loads (Implements: SK-10a, SK-97).
		return &CompiledReference{
				HITLTier: Tier3MandatoryApproval,
			},
			[]string{unsupportedSkillField("compiled_reference")},
			[]string{"compiled_reference: must be a mapping"}
	}
	ref := &CompiledReference{}
	var ignored, problems []string
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i].Value
		v := derefSkillNode(n.Content[i+1])
		if !knownRefKeys[k] {
			problems = append(problems, fmt.Sprintf("compiled_reference: unknown key %q%s", k, didYouMean(k, knownRefKeys)))
			continue
		}
		if isSkillNullNode(v) {
			continue
		}
		applyCompiledRefField(ref, k, v, &ignored, &problems)
	}
	return ref, ignored, problems
}

func applyCompiledRefField(ref *CompiledReference, k string, v *yaml.Node, ignored, problems *[]string) {
	switch k {
	case "skill_id":
		if v.Kind == yaml.ScalarNode {
			ref.SkillID = v.Value
			return
		}
		*ignored = append(*ignored, unsupportedSkillField("compiled_reference.skill_id"))
	case "sha256_hash":
		if v.Kind == yaml.ScalarNode {
			ref.SHA256Hash = v.Value
			return
		}
		*ignored = append(*ignored, unsupportedSkillField("compiled_reference.sha256_hash"))
	case "hitl_tier":
		var tier HITLTier
		if err := tier.UnmarshalYAML(v); err != nil {
			ref.HITLTier = Tier3MandatoryApproval
			*problems = append(*problems, fmt.Sprintf("compiled_reference: hitl_tier: %v", err))
			return
		}
		ref.HITLTier = tier
	}
}

func decodeScripts(n *yaml.Node) ([]ScriptDefinition, []string, []string) {
	if n.Kind != yaml.SequenceNode {
		return nil, []string{unsupportedSkillField("scripts")}, nil
	}
	var (
		scripts  []ScriptDefinition
		ignored  []string
		problems []string
	)
	for i, elem := range n.Content {
		elem = derefSkillNode(elem)
		label := fmt.Sprintf("scripts[%d]", i)
		if elem == nil || elem.Kind != yaml.MappingNode {
			ignored = append(ignored, unsupportedSkillField(label))
			continue
		}
		sc, ign, probs := decodeScriptMapping(label, elem)
		scripts = append(scripts, sc)
		ignored = append(ignored, ign...)
		problems = append(problems, probs...)
	}
	return scripts, ignored, problems
}

func decodeScriptMapping(label string, n *yaml.Node) (ScriptDefinition, []string, []string) {
	var (
		sc       ScriptDefinition
		ignored  []string
		problems []string
	)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i].Value
		v := derefSkillNode(n.Content[i+1])
		if !knownScriptKeys[k] {
			problems = append(problems, fmt.Sprintf("%s: unknown key %q%s", label, k, didYouMean(k, knownScriptKeys)))
			continue
		}
		if isSkillNullNode(v) {
			continue
		}
		applyScriptField(&sc, label, k, v, &ignored, &problems)
	}
	return sc, ignored, problems
}

var scriptStringSetters = map[string]func(*ScriptDefinition, string){
	"name":            func(s *ScriptDefinition, v string) { s.Name = v },
	"description":     func(s *ScriptDefinition, v string) { s.Description = v },
	"inline_code":     func(s *ScriptDefinition, v string) { s.InlineCode = v },
	"storage_uri":     func(s *ScriptDefinition, v string) { s.StorageURI = v },
	"relative_path":   func(s *ScriptDefinition, v string) { s.RelativePath = v },
	"entry_point":     func(s *ScriptDefinition, v string) { s.EntryPoint = v },
	"storage_sha256":  func(s *ScriptDefinition, v string) { s.StorageSHA256 = v },
	"requires_python": func(s *ScriptDefinition, v string) { s.RequiresPython = v },
}

func applyScriptField(sc *ScriptDefinition, label, key string, val *yaml.Node, ignored, problems *[]string) {
	if setStr, ok := scriptStringSetters[key]; ok {
		if val.Kind != yaml.ScalarNode {
			*ignored = append(*ignored, unsupportedSkillField(label+"."+key))
			return
		}
		setStr(sc, val.Value)
		return
	}
	switch key {
	case "language":
		var lang ScriptLanguage
		if err := lang.UnmarshalYAML(val); err != nil {
			sc.Language = LanguageUnspecified
			*problems = append(*problems, fmt.Sprintf("%s: %v", label, err))
			*ignored = append(*ignored, unsupportedSkillField(label+".language"))
			return
		}
		sc.Language = lang
	case "dependencies":
		deps, ok := decodeStringListOrCSV(val)
		sc.Dependencies = deps
		if !ok {
			*ignored = append(*ignored, unsupportedSkillField(label+".dependencies"))
		}
	case "timeout_seconds":
		if secs, ok := decodeSkillInt(val); ok {
			sc.TimeoutSeconds = secs
			return
		}
		*ignored = append(*ignored, unsupportedSkillField(label+".timeout_seconds"))
	case "environment_variables":
		m, ign := decodeStringMap(val, label+".environment_variables")
		sc.EnvironmentVariables = m
		*ignored = append(*ignored, ign...)
	}
}

func decodeResourceRequirements(n *yaml.Node) ([]ResourceRequirement, bool) {
	if n.Kind != yaml.SequenceNode {
		return nil, false
	}
	out := make([]ResourceRequirement, 0, len(n.Content))
	allOK := true
	for _, elem := range n.Content {
		elem = derefSkillNode(elem)
		if elem == nil || elem.Kind != yaml.MappingNode {
			allOK = false
			continue
		}
		var r ResourceRequirement
		if err := elem.Decode(&r); err != nil {
			allOK = false
			continue
		}
		out = append(out, r)
	}
	return out, allOK
}

// yamlKeys are the YAML keys of struct type t's fields.
func yamlKeys(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		switch {
		case f.Anonymous:
			maps.Copy(out, yamlKeys(f.Type))
		case name != "" && name != "-":
			out[name] = true
		}
	}
	return out
}

// didYouMean is " (did you mean "k"?)" for the known key k is a near miss
// of: the same but for case, '-', '_' or a plural, or one letter off.
func didYouMean(k string, known map[string]bool) string {
	norm := func(s string) string {
		s = strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(s))
		return strings.TrimSuffix(s, "s")
	}
	for _, c := range slices.Sorted(maps.Keys(known)) {
		if norm(c) == norm(k) || len(c) >= 5 && editDistance(c, k) <= 1 {
			return fmt.Sprintf(" (did you mean %q?)", c)
		}
	}
	return ""
}

// editDistance is the edit distance between a and b, a swap of two
// letters next to each other counting as one edit (agnets is agents).
func editDistance(a, b string) int {
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}
