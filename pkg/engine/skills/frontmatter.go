// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package skills

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	knownSkillKeys  = yamlKeys(reflect.TypeFor[SkillMetadata]())
	knownHintsKeys  = yamlKeys(reflect.TypeFor[ExecutionHints]())
	knownRefKeys    = yamlKeys(reflect.TypeFor[CompiledReference]())
	knownScriptKeys = yamlKeys(reflect.TypeFor[ScriptDefinition]())
)

// decodeSkillFrontmatter decodes SKILL.md YAML frontmatter resiliently
// field-by-field so unknown top-level keys or unsupported optional shapes do
// not prevent the core skill (name, description, instructions) from loading,
// while preserving SK-10a typo detection for security-critical sub-blocks
// (Implements: SK-10a, SK-97, SK-100).
func decodeSkillFrontmatter(frontmatterBytes []byte) (SkillMetadata, []string, []string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(frontmatterBytes, &doc); err != nil {
		return SkillMetadata{}, nil, nil, err
	}
	if len(doc.Content) == 0 {
		return SkillMetadata{}, nil, nil, nil
	}
	root := derefSkillNode(doc.Content[0])
	if isSkillNullNode(root) {
		return SkillMetadata{}, nil, nil, nil
	}
	if root.Kind != yaml.MappingNode {
		return SkillMetadata{}, nil, nil, fmt.Errorf("frontmatter must be a YAML mapping")
	}

	var (
		meta     SkillMetadata
		ignored  []string
		problems []string
	)
	for i := 0; i+1 < len(root.Content); i += 2 {
		key := root.Content[i].Value
		val := derefSkillNode(root.Content[i+1])
		applySkillField(&meta, key, val, &ignored, &problems)
	}
	if len(ignored) > 0 {
		slices.Sort(ignored)
		ignored = slices.Compact(ignored)
	}
	return meta, ignored, problems, nil
}

func derefSkillNode(n *yaml.Node) *yaml.Node {
	for depth := 0; n != nil && n.Kind == yaml.AliasNode && n.Alias != nil && depth < 16; depth++ {
		n = n.Alias
	}
	return n
}

func isSkillNullNode(n *yaml.Node) bool {
	return n == nil || (n.Kind == yaml.ScalarNode && n.Tag == "!!null")
}

func unsupportedSkillField(key string) string {
	return key + " (unsupported value)"
}

var skillScalarSetters = map[string]func(*SkillMetadata, string){
	"name":          func(m *SkillMetadata, v string) { m.Name = v },
	"description":   func(m *SkillMetadata, v string) { m.Description = v },
	"license":       func(m *SkillMetadata, v string) { m.License = v },
	"compatibility": func(m *SkillMetadata, v string) { m.Compatibility = v },
	"version":       func(m *SkillMetadata, v string) { m.Version = v },
	"author":        func(m *SkillMetadata, v string) { m.Author = v },
	"category":      func(m *SkillMetadata, v string) { m.Category = v },
	"skill_id":      func(m *SkillMetadata, v string) { m.SkillID = v },
	"uri":           func(m *SkillMetadata, v string) { m.URI = v },
	"source_uri":    func(m *SkillMetadata, v string) { m.SourceURI = v },
}

var skillListSetters = map[string]func(*SkillMetadata, []string){
	"tags":            func(m *SkillMetadata, v []string) { m.Tags = v },
	"agents":          func(m *SkillMetadata, v []string) { m.Agents = v },
	"skills":          func(m *SkillMetadata, v []string) { m.Members = v },
	"trigger_phrases": func(m *SkillMetadata, v []string) { m.TriggerPhrases = v },
}

var skillComplexDecoders = map[string]func(*SkillMetadata, *yaml.Node, *[]string, *[]string){
	"allowed-tools": func(m *SkillMetadata, v *yaml.Node, ignored, _ *[]string) {
		s, ok := decodeSpaceJoinedStrings(v)
		m.AllowedTools = s
		if !ok {
			*ignored = append(*ignored, unsupportedSkillField("allowed-tools"))
		}
	},
	"allowed_tools": func(m *SkillMetadata, v *yaml.Node, ignored, _ *[]string) {
		s, ok := decodeSpaceJoinedStrings(v)
		m.AllowedToolsLegacy = s
		if !ok {
			*ignored = append(*ignored, unsupportedSkillField("allowed_tools"))
		}
	},
	"metadata": func(m *SkillMetadata, v *yaml.Node, ignored, _ *[]string) {
		kv, ign := decodeStringMap(v, "metadata")
		m.Metadata = kv
		*ignored = append(*ignored, ign...)
	},
	"authors": func(m *SkillMetadata, v *yaml.Node, ignored, _ *[]string) {
		authors, ok := decodeAuthors(v)
		m.Authors = authors
		if !ok {
			*ignored = append(*ignored, unsupportedSkillField("authors"))
		}
	},
	"tool_requirements": func(m *SkillMetadata, v *yaml.Node, ignored, _ *[]string) {
		reqs, ok := decodeToolRequirements(v)
		m.ToolRequirements = reqs
		if !ok {
			*ignored = append(*ignored, unsupportedSkillField("tool_requirements"))
		}
	},
	"execution_hints": func(m *SkillMetadata, v *yaml.Node, ignored, problems *[]string) {
		h, ign, probs := decodeExecutionHints(v)
		m.ExecutionHints = h
		*ignored = append(*ignored, ign...)
		*problems = append(*problems, probs...)
	},
	"compiled_reference": func(m *SkillMetadata, v *yaml.Node, ignored, problems *[]string) {
		ref, ign, probs := decodeCompiledReference(v)
		m.CompiledReference = ref
		*ignored = append(*ignored, ign...)
		*problems = append(*problems, probs...)
	},
	"scripts": func(m *SkillMetadata, v *yaml.Node, ignored, problems *[]string) {
		sc, ign, probs := decodeScripts(v)
		m.Scripts = sc
		*ignored = append(*ignored, ign...)
		*problems = append(*problems, probs...)
	},
	"resources": func(m *SkillMetadata, v *yaml.Node, ignored, _ *[]string) {
		res, ok := decodeResourceRequirements(v)
		m.ResourceRequirements = res
		if !ok {
			*ignored = append(*ignored, unsupportedSkillField("resources"))
		}
	},
}

func applySkillField(meta *SkillMetadata, key string, val *yaml.Node, ignored, problems *[]string) {
	if isSkillNullNode(val) {
		if !knownSkillKeys[key] {
			recordUnknownTopLevel(key, val, ignored, problems)
		}
		return
	}
	if setScalar, ok := skillScalarSetters[key]; ok {
		if val.Kind != yaml.ScalarNode {
			if key != "name" {
				*ignored = append(*ignored, unsupportedSkillField(key))
			}
			return
		}
		setScalar(meta, val.Value)
		return
	}
	if setList, ok := skillListSetters[key]; ok {
		items, ok := decodeStringListOrCSV(val)
		setList(meta, items)
		if !ok {
			*ignored = append(*ignored, unsupportedSkillField(key))
		}
		return
	}
	if decode, ok := skillComplexDecoders[key]; ok {
		decode(meta, val, ignored, problems)
		return
	}
	recordUnknownTopLevel(key, val, ignored, problems)
}

func recordUnknownTopLevel(key string, val *yaml.Node, ignored, problems *[]string) {
	// Claude Code's scalar "agent: Explore" is not a misspelt "agents" list (SK-10a).
	if key == "agent" && val != nil && val.Kind == yaml.ScalarNode {
		*ignored = append(*ignored, key)
		return
	}
	if hint := didYouMean(key, knownSkillKeys); hint != "" {
		*problems = append(*problems, fmt.Sprintf("unknown key %q%s", key, hint))
		return
	}
	*ignored = append(*ignored, key)
}

func decodeSpaceJoinedStrings(n *yaml.Node) (string, bool) {
	if n.Kind == yaml.ScalarNode {
		return n.Value, true
	}
	if n.Kind != yaml.SequenceNode {
		return "", false
	}
	parts := make([]string, 0, len(n.Content))
	allOK := true
	for _, elem := range n.Content {
		elem = derefSkillNode(elem)
		if isSkillNullNode(elem) || elem.Kind != yaml.ScalarNode {
			allOK = false
			continue
		}
		if s := strings.TrimSpace(elem.Value); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " "), allOK
}

func decodeStringListOrCSV(n *yaml.Node) ([]string, bool) {
	if n.Kind == yaml.ScalarNode {
		var out []string
		for _, part := range strings.Split(n.Value, ",") {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
		return out, true
	}
	if n.Kind != yaml.SequenceNode {
		return nil, false
	}
	out := make([]string, 0, len(n.Content))
	allOK := true
	for _, elem := range n.Content {
		elem = derefSkillNode(elem)
		if isSkillNullNode(elem) || elem.Kind != yaml.ScalarNode {
			allOK = false
			continue
		}
		out = append(out, elem.Value)
	}
	return out, allOK
}

func decodeStringMap(n *yaml.Node, prefix string) (map[string]string, []string) {
	if n.Kind != yaml.MappingNode {
		return nil, []string{unsupportedSkillField(prefix)}
	}
	var out map[string]string
	var ignored []string
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i].Value
		v := derefSkillNode(n.Content[i+1])
		if v == nil || v.Kind != yaml.ScalarNode {
			ignored = append(ignored, prefix+"."+k)
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		if v.Tag == "!!null" {
			out[k] = ""
		} else {
			out[k] = v.Value
		}
	}
	return out, ignored
}

func decodeAuthors(n *yaml.Node) ([]AuthorDetails, bool) {
	if n.Kind != yaml.SequenceNode {
		return nil, false
	}
	out := make([]AuthorDetails, 0, len(n.Content))
	allOK := true
	for _, elem := range n.Content {
		elem = derefSkillNode(elem)
		if isSkillNullNode(elem) {
			allOK = false
			continue
		}
		switch elem.Kind {
		case yaml.ScalarNode:
			out = append(out, AuthorDetails{Name: elem.Value})
		case yaml.MappingNode:
			var a AuthorDetails
			if err := elem.Decode(&a); err != nil {
				allOK = false
				continue
			}
			out = append(out, a)
		default:
			allOK = false
		}
	}
	return out, allOK
}

func decodeSkillInt(n *yaml.Node) (int, bool) {
	if n.Kind != yaml.ScalarNode {
		return 0, false
	}
	var v int
	if err := n.Decode(&v); err != nil {
		return 0, false
	}
	return v, true
}

func decodeSkillBool(n *yaml.Node) (bool, bool) {
	if n.Kind != yaml.ScalarNode {
		return false, false
	}
	var v bool
	if err := n.Decode(&v); err != nil {
		return false, false
	}
	return v, true
}
