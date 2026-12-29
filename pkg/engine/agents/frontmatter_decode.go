// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package agents

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/retail-cortex/blitz/pkg/agentpkg"
	"gopkg.in/yaml.v3"
)

type decodedAgentFrontmatter struct {
	meta          AgentMetadata
	ignored       []string
	validationErr error
}

// decodeAgentFrontmatter decodes YAML frontmatter resiliently field-by-field
// so unknown top-level keys or unsupported optional shapes are recorded in
// ignored instead of preventing the agent from loading, while recognized
// security/execution-boundary Blitz keys fail closed with a validation error
// when given invalid YAML types (Implements: AG-02, AG-45, TIER-02).
func decodeAgentFrontmatter(frontmatterBytes []byte) (decodedAgentFrontmatter, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(frontmatterBytes, &doc); err != nil {
		return decodedAgentFrontmatter{}, err
	}
	if len(doc.Content) == 0 {
		return decodedAgentFrontmatter{}, nil
	}
	root := derefAgentNode(doc.Content[0])
	if isAgentNullNode(root) {
		return decodedAgentFrontmatter{}, nil
	}
	if root.Kind != yaml.MappingNode {
		return decodedAgentFrontmatter{}, fmt.Errorf("frontmatter must be a YAML mapping")
	}

	var meta AgentMetadata
	var ignored []string
	var valErrs []error
	for i := 0; i+1 < len(root.Content); i += 2 {
		key := root.Content[i].Value
		val := derefAgentNode(root.Content[i+1])
		applyAgentField(&meta, key, val, &ignored, &valErrs)
	}
	if len(ignored) > 0 {
		slices.Sort(ignored)
		ignored = slices.Compact(ignored)
	}
	return decodedAgentFrontmatter{
		meta:          meta,
		ignored:       ignored,
		validationErr: errors.Join(valErrs...),
	}, nil
}

func derefAgentNode(n *yaml.Node) *yaml.Node {
	for depth := 0; n != nil && n.Kind == yaml.AliasNode && n.Alias != nil && depth < 16; depth++ {
		n = n.Alias
	}
	return n
}

func isAgentNullNode(n *yaml.Node) bool {
	return n == nil || (n.Kind == yaml.ScalarNode && n.Tag == "!!null")
}

func unsupportedField(key string) string {
	return key + " (unsupported value)"
}

var agentStringFieldSetters = map[string]func(*AgentMetadata, string){
	"name":            func(m *AgentMetadata, v string) { m.Name = v },
	"display_name":    func(m *AgentMetadata, v string) { m.DisplayName = v },
	"description":     func(m *AgentMetadata, v string) { m.Description = v },
	"default_model":   func(m *AgentMetadata, v string) { m.DefaultModel = v },
	"tier":            func(m *AgentMetadata, v string) { m.Tier = v },
	"agency_level":    func(m *AgentMetadata, v string) { m.AgencyLevel = v },
	"permission_mode": func(m *AgentMetadata, v string) { m.PermissionMode = v },
	"isolation":       func(m *AgentMetadata, v string) { m.Isolation = v },
	"effort":          func(m *AgentMetadata, v string) { m.Effort = v },
	"lock":            func(m *AgentMetadata, v string) { m.Lock = v },
}

var agentFieldDecoders = map[string]func(*AgentMetadata, *yaml.Node) bool{
	"tools": func(m *AgentMetadata, v *yaml.Node) bool {
		tools, ok := decodeAgentTools(v)
		m.Tools = tools
		return ok
	},
	"skills": func(m *AgentMetadata, v *yaml.Node) bool {
		deps, ok := decodeAgentSkills(v)
		m.Skills = deps
		return ok
	},
	"groups": func(m *AgentMetadata, v *yaml.Node) bool {
		groups, ok := decodeAgentStringSlice(v)
		m.Groups = groups
		return ok
	},
	"max_turns": func(m *AgentMetadata, v *yaml.Node) bool {
		n, ok := decodeAgentInt(v)
		if ok {
			m.MaxTurns = n
		}
		return ok
	},
	"background": func(m *AgentMetadata, v *yaml.Node) bool {
		b, ok := decodeAgentBool(v)
		if ok {
			m.Background = b
		}
		return ok
	},
	"temperature": func(m *AgentMetadata, v *yaml.Node) bool {
		f, ok := decodeAgentFloat(v)
		if ok {
			m.Temperature = &f
		}
		return ok
	},
	"top_p": func(m *AgentMetadata, v *yaml.Node) bool {
		f, ok := decodeAgentFloat(v)
		if ok {
			m.TopP = &f
		}
		return ok
	},
	"max_tokens": func(m *AgentMetadata, v *yaml.Node) bool {
		n, ok := decodeAgentInt(v)
		if ok {
			m.MaxTokens = &n
		}
		return ok
	},
	"thinking_budget": func(m *AgentMetadata, v *yaml.Node) bool {
		n, ok := decodeAgentInt(v)
		if ok {
			m.ThinkingBudget = &n
		}
		return ok
	},
}

// strictAgentFieldErrors maps recognized security and execution-boundary Blitz
// keys to the validation error returned when their YAML value has an invalid
// type, preventing silent downgrade to permissive defaults (Implements: AG-02, TIER-02).
var strictAgentFieldErrors = map[string]string{
	"permission_mode": "permission_mode: must be a string",
	"agency_level":    "agency_level: must be a string",
	"isolation":       "isolation: must be a string",
	"tier":            "tier: must be a string",
	"max_turns":       "max_turns: must be an integer",
}

func applyAgentField(meta *AgentMetadata, key string, val *yaml.Node, ignored *[]string, valErrs *[]error) {
	if isAgentNullNode(val) {
		if _, ok := agentStringFieldSetters[key]; !ok {
			if _, ok := agentFieldDecoders[key]; !ok {
				*ignored = append(*ignored, key)
			}
		}
		return
	}
	if setStr, ok := agentStringFieldSetters[key]; ok {
		if val.Kind != yaml.ScalarNode {
			if msg, strict := strictAgentFieldErrors[key]; strict {
				*valErrs = append(*valErrs, errors.New(msg))
				return
			}
			if key != "name" {
				*ignored = append(*ignored, unsupportedField(key))
			}
			return
		}
		setStr(meta, val.Value)
		return
	}
	if decode, ok := agentFieldDecoders[key]; ok {
		if !decode(meta, val) {
			if msg, strict := strictAgentFieldErrors[key]; strict {
				*valErrs = append(*valErrs, errors.New(msg))
				return
			}
			*ignored = append(*ignored, unsupportedField(key))
		}
		return
	}
	*ignored = append(*ignored, key)
}

func decodeAgentInt(n *yaml.Node) (int, bool) {
	if n.Kind != yaml.ScalarNode {
		return 0, false
	}
	var v int
	if err := n.Decode(&v); err != nil {
		return 0, false
	}
	return v, true
}

func decodeAgentFloat(n *yaml.Node) (float64, bool) {
	if n.Kind != yaml.ScalarNode {
		return 0, false
	}
	var v float64
	if err := n.Decode(&v); err != nil {
		return 0, false
	}
	return v, true
}

func decodeAgentBool(n *yaml.Node) (bool, bool) {
	if n.Kind != yaml.ScalarNode {
		return false, false
	}
	var v bool
	if err := n.Decode(&v); err != nil {
		return false, false
	}
	return v, true
}

// decodeAgentTools accepts either a YAML sequence of strings or a
// comma/whitespace-separated scalar string (e.g. "Read, Grep, Glob").
func decodeAgentTools(n *yaml.Node) ([]string, bool) {
	if n.Kind == yaml.ScalarNode {
		return strings.FieldsFunc(n.Value, func(r rune) bool {
			return r == ',' || unicode.IsSpace(r)
		}), true
	}
	return decodeAgentStringSlice(n)
}

func decodeAgentStringSlice(n *yaml.Node) ([]string, bool) {
	if n.Kind != yaml.SequenceNode {
		return nil, false
	}
	if len(n.Content) == 0 {
		return []string{}, true
	}
	out := make([]string, 0, len(n.Content))
	allOK := true
	for _, elem := range n.Content {
		elem = derefAgentNode(elem)
		if isAgentNullNode(elem) || elem.Kind != yaml.ScalarNode {
			allOK = false
			continue
		}
		out = append(out, elem.Value)
	}
	return out, allOK
}

// decodeAgentSkills decodes Blitz's skills dependency sequence (strings or
// {name, version} mappings) while ignoring third-party map/object shapes
// (Implements: AG-45).
func decodeAgentSkills(n *yaml.Node) ([]agentpkg.Dep, bool) {
	if n.Kind != yaml.SequenceNode {
		return nil, false
	}
	var out []agentpkg.Dep
	allOK := true
	for _, elem := range n.Content {
		dep, ok := decodeAgentDepItem(derefAgentNode(elem))
		if !ok {
			allOK = false
			continue
		}
		out = append(out, dep)
	}
	return out, allOK
}

func decodeAgentDepItem(elem *yaml.Node) (agentpkg.Dep, bool) {
	if isAgentNullNode(elem) {
		return agentpkg.Dep{}, false
	}
	if elem.Kind == yaml.ScalarNode {
		var d agentpkg.Dep
		if err := elem.Decode(&d); err != nil {
			return agentpkg.Dep{}, false
		}
		return d, true
	}
	if elem.Kind == yaml.MappingNode {
		return decodeAgentDepMapping(elem)
	}
	return agentpkg.Dep{}, false
}

func decodeAgentDepMapping(n *yaml.Node) (agentpkg.Dep, bool) {
	var dep agentpkg.Dep
	var hasName bool
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i].Value
		v := derefAgentNode(n.Content[i+1])
		switch k {
		case "name":
			if isAgentNullNode(v) || v.Kind != yaml.ScalarNode {
				return agentpkg.Dep{}, false
			}
			dep.Name = v.Value
			hasName = true
		case "version":
			if isAgentNullNode(v) {
				continue
			}
			if v.Kind != yaml.ScalarNode {
				return agentpkg.Dep{}, false
			}
			dep.Version = v.Value
		default:
			// Third-party object shape (extra keys outside Blitz's {name, version}).
			return agentpkg.Dep{}, false
		}
	}
	return dep, hasName
}
