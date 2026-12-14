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

// Package a2ui is the part of A2UI v0.9 (https://a2ui.org) a workflow's
// human task uses, on the service's side (spec_043_workflows WF-18): a
// form as the standard server-to-client messages any A2UI renderer can
// draw, and an answer (the client-to-server action message) checked
// against the form before a run goes on, so no client is trusted to have
// checked it. Nothing in a form runs as code: its functions are this
// package's catalog, by name.
package a2ui

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Version is the A2UI version the messages carry.
const Version = "v0.9"

// CatalogID is the basic catalog's, whose components and functions forms use.
const CatalogID = "https://a2ui.org/specification/v0_9/catalogs/basic/catalog.json"

// Form is a surface's components (a flat list, one with the id root) and
// its data model.
type Form struct {
	Components []map[string]any `json:"components" yaml:"components"`
	Data       map[string]any   `json:"data,omitempty" yaml:"data,omitempty"`
}

// Messages is the form as A2UI's server-to-client messages for a surface:
// createSurface, updateComponents and updateDataModel (the whole model).
func (f Form) Messages(surfaceID string) []map[string]any {
	data := f.Data
	if data == nil {
		data = map[string]any{}
	}
	return []map[string]any{
		{"version": Version, "createSurface": map[string]any{"surfaceId": surfaceID, "catalogId": CatalogID, "sendDataModel": true}},
		{"version": Version, "updateComponents": map[string]any{"surfaceId": surfaceID, "components": f.Components}},
		{"version": Version, "updateDataModel": map[string]any{"surfaceId": surfaceID, "path": "/", "value": data}},
	}
}

// FormOf reads a surface's form back from its messages (the last
// components and the whole model they set; a path's update is applied).
// It is test support: the round-trip check of Messages, here and in
// pkg/service/server's tests (the page parses forms itself).
func FormOf(messages []map[string]any) (Form, string, error) {
	var f Form
	surface := ""
	for _, m := range messages {
		switch {
		case m["createSurface"] != nil:
			cs, _ := m["createSurface"].(map[string]any)
			surface, _ = cs["surfaceId"].(string)
		case m["updateComponents"] != nil:
			uc, _ := m["updateComponents"].(map[string]any)
			list, _ := uc["components"].([]any)
			f.Components = f.Components[:0]
			for _, c := range list {
				if cm, ok := c.(map[string]any); ok {
					f.Components = append(f.Components, cm)
				}
			}
		case m["updateDataModel"] != nil:
			ud, _ := m["updateDataModel"].(map[string]any)
			path, _ := ud["path"].(string)
			if path == "" || path == "/" {
				f.Data, _ = ud["value"].(map[string]any)
			} else {
				f.Data = SetPath(f.Data, path, ud["value"])
			}
		}
	}
	if surface == "" {
		return f, "", errors.New("no createSurface message")
	}
	if !f.HasRoot() {
		return f, surface, errors.New("no component with the id root")
	}
	return f, surface, nil
}

// HasRoot reports whether a component has the id root.
func (f Form) HasRoot() bool {
	for _, c := range f.Components {
		if c["id"] == "root" {
			return true
		}
	}
	return false
}

// Action is a client's answer: A2UI's action message, from a button.
type Action struct {
	Name              string         `json:"name"`
	SurfaceID         string         `json:"surfaceId"`
	SourceComponentID string         `json:"sourceComponentId"`
	Timestamp         string         `json:"timestamp"`
	Context           map[string]any `json:"context"`
}

// ParseAction reads a client-to-server message ({"version": "v0.9",
// "action": {...}}); an error message, or anything else, is an error.
func ParseAction(raw []byte) (Action, error) {
	var m struct {
		Version string          `json:"version"`
		Action  *Action         `json:"action"`
		Error   json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return Action{}, fmt.Errorf("not an A2UI message: %w", err)
	}
	if m.Version != Version {
		return Action{}, fmt.Errorf("A2UI version %q, not %s", m.Version, Version)
	}
	if m.Action == nil {
		return Action{}, errors.New("not an action message")
	}
	if m.Action.Name == "" || m.Action.SourceComponentID == "" {
		return Action{}, errors.New("an action needs its name and the component it came from")
	}
	if m.Action.Context == nil {
		m.Action.Context = map[string]any{}
	}
	return *m.Action, nil
}

// Problem is why an answer isn't accepted: a component's failing check,
// or what's wrong with the action itself (Component empty).
type Problem struct {
	Component string `json:"component,omitempty"`
	Message   string `json:"message"`
}

// String is the problem as a line: the component, then the message.
func (p Problem) String() string {
	if p.Component == "" {
		return p.Message
	}
	return p.Component + ": " + p.Message
}
