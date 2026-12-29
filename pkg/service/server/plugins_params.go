// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/plugins"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// Dynamic plugin settings RPCs on ConfigService (GetPluginConfig, SetPluginConfig).
// Implements: SRV-09, PLG-55

func (h configService) GetPluginConfig(_ context.Context, r req[pb.GetPluginConfigRequest]) (*connect.Response[pb.GetPluginConfigResponse], error) {
	msg, err := reqMsg(r)
	if err != nil {
		return nil, err
	}
	if h.s.pluginsOrgOff() { // Implements: PLG-48, EN-35
		return nil, pluginError(config.ErrOrgPlugins)
	}
	name := strings.TrimSpace(msg.Name)
	if name == "" {
		return nil, invalid(errors.New("name is required"))
	}
	wsDir, err := scope(msg.Workspace)
	if err != nil {
		return nil, err
	}
	inst, p, err := h.loadInstalledPlugin(name)
	if err != nil {
		return nil, pluginError(err)
	}
	params, wsState, err := buildPluginConfigState(h.s.configDir, wsDir, inst.Name, p.ConfigParams)
	if err != nil {
		return nil, invalid(err)
	}
	return ok(&pb.GetPluginConfigResponse{
		Name:             inst.Name,
		Params:           params,
		WorkspaceEnabled: wsState,
		GlobalEnabled:    inst.Enabled,
	})
}

func (h configService) SetPluginConfig(ctx context.Context, r req[pb.SetPluginConfigRequest]) (*connect.Response[pb.SetPluginConfigResponse], error) {
	msg, err := reqMsg(r)
	if err != nil {
		return nil, err
	}
	if h.s.pluginsOrgOff() { // Implements: PLG-48, EN-35
		return nil, pluginError(config.ErrOrgPlugins)
	}
	name := strings.TrimSpace(msg.Name)
	if name == "" {
		return nil, invalid(errors.New("name is required"))
	}
	wsDir, err := scope(msg.Workspace)
	if err != nil {
		return nil, err
	}
	inst, p, err := h.loadInstalledPlugin(name)
	if err != nil {
		return nil, pluginError(err)
	}
	validated, wsEnabled, err := validateSetPluginConfigRequest(inst.Name, wsDir, p.ConfigParams, msg)
	if err != nil {
		return nil, invalid(err)
	}
	targetPath := config.ScopeConfigPath(h.s.configDir, wsDir)
	if targetPath == "" {
		return nil, invalid(errors.New("no settings directory"))
	}
	if err := applyPluginConfigEdits(targetPath, inst.Name, msg.ResetKeys, validated, wsEnabled); err != nil {
		return nil, invalid(err)
	}
	h.s.refreshOpenWorkspacesPluginConfig(ctx, wsDir)

	params, wsState, err := buildPluginConfigState(h.s.configDir, wsDir, inst.Name, p.ConfigParams)
	if err != nil {
		return nil, invalid(err)
	}
	return ok(&pb.SetPluginConfigResponse{
		Name:             inst.Name,
		Params:           params,
		WorkspaceEnabled: wsState,
		GlobalEnabled:    inst.Enabled,
	})
}

func (h configService) loadInstalledPlugin(name string) (plugins.Installed, *plugins.Plugin, error) {
	store := h.s.pluginStore()
	inst, err := store.Get(name)
	if err != nil {
		return plugins.Installed{}, nil, err
	}
	p, err := plugins.Read(store.PluginDir(inst))
	if err != nil {
		return plugins.Installed{}, nil, err
	}
	return inst, p, nil
}

func validateSetPluginConfigRequest(name, wsDir string, schema []plugins.ConfigParam, msg *pb.SetPluginConfigRequest) (map[string]any, string, error) {
	wsEnabled := strings.TrimSpace(msg.WorkspaceEnabled)
	if wsEnabled != "" {
		if wsDir == "" {
			return nil, "", errors.New("workspace_enabled requires a workspace")
		}
		switch wsEnabled {
		case config.PluginWorkspaceInherit, config.PluginWorkspaceEnable, config.PluginWorkspaceDisable:
		default:
			return nil, "", fmt.Errorf("invalid workspace_enabled %q (expected inherit, enable, or disable)", wsEnabled)
		}
	}
	byKey := make(map[string]plugins.ConfigParam, len(schema))
	for _, p := range schema {
		byKey[p.Key] = p
	}
	for _, k := range msg.ResetKeys {
		if _, ok := byKey[k]; !ok {
			return nil, "", fmt.Errorf("unknown parameter %q for plugin %q", k, name)
		}
	}
	validated := make(map[string]any, len(msg.ValuesJson))
	for _, k := range slices.Sorted(maps.Keys(msg.ValuesJson)) {
		param, ok := byKey[k]
		if !ok {
			return nil, "", fmt.Errorf("unknown parameter %q for plugin %q", k, name)
		}
		var raw any
		if err := json.Unmarshal([]byte(msg.ValuesJson[k]), &raw); err != nil {
			return nil, "", fmt.Errorf("parameter %q: invalid JSON: %w", k, err)
		}
		norm, err := plugins.ValidateParamValue(param, raw)
		if err != nil {
			return nil, "", err
		}
		validated[k] = norm
	}
	return validated, wsEnabled, nil
}

func applyPluginConfigEdits(targetPath, name string, resetKeys []string, values map[string]any, wsEnabled string) error {
	for _, k := range resetKeys {
		if err := config.UnsetPluginParam(targetPath, name, k); err != nil {
			return err
		}
	}
	for _, k := range slices.Sorted(maps.Keys(values)) {
		if err := config.SetPluginParam(targetPath, name, k, values[k]); err != nil {
			return err
		}
	}
	if wsEnabled != "" {
		if err := config.SetPluginWorkspaceEnabled(targetPath, name, wsEnabled); err != nil {
			return err
		}
	}
	return nil
}

func buildPluginConfigState(cfgDir, wsDir, pluginName string, schema []plugins.ConfigParam) ([]*pb.PluginConfigParam, string, error) {
	globalOwn, err := config.ReadScopePluginSettings(cfgDir, "", pluginName)
	if err != nil {
		return nil, "", err
	}
	var wsOwn map[string]any
	wsState := config.PluginWorkspaceInherit
	if wsDir != "" {
		wsOwn, err = config.ReadScopePluginSettings(cfgDir, wsDir, pluginName)
		if err != nil {
			return nil, "", err
		}
		wsState, err = config.ReadScopePluginWorkspaceState(cfgDir, wsDir, pluginName)
		if err != nil {
			return nil, "", err
		}
	}
	globalResolved := plugins.ResolvePluginSettings(schema, globalOwn)
	out := make([]*pb.PluginConfigParam, 0, len(schema))
	for _, param := range schema {
		defaultJSON := marshalParamJSON(param, param.DefaultValue)
		var inheritedJSON, valueJSON string
		var overridden bool
		if wsDir == "" {
			inheritedJSON = defaultJSON
			valueJSON = inheritedJSON
			if raw, ok := globalOwn[param.Key]; ok {
				if norm, verr := plugins.ValidateParamValue(param, raw); verr == nil {
					overridden = true
					valueJSON = marshalJSONString(norm)
				}
			}
		} else {
			if gv, ok := globalResolved[param.Key]; ok {
				inheritedJSON = marshalJSONString(gv)
			}
			valueJSON = inheritedJSON
			if raw, ok := wsOwn[param.Key]; ok {
				if norm, verr := plugins.ValidateParamValue(param, raw); verr == nil {
					overridden = true
					valueJSON = marshalJSONString(norm)
				}
			}
		}
		out = append(out, &pb.PluginConfigParam{
			Key:                param.Key,
			DisplayName:        param.DisplayName,
			Description:        param.Description,
			Type:               param.Type,
			DefaultValueJson:   defaultJSON,
			ListValues:         slices.Clone(param.ListValues),
			ValueJson:          valueJSON,
			InheritedValueJson: inheritedJSON,
			IsOverridden:       overridden,
		})
	}
	return out, wsState, nil
}

func marshalParamJSON(param plugins.ConfigParam, val any) string {
	if val == nil {
		return ""
	}
	norm, err := plugins.ValidateParamValue(param, val)
	if err != nil {
		return ""
	}
	return marshalJSONString(norm)
}

func marshalJSONString(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(data)
}
