// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// The models forms suggest and check names against: each configured
// provider's list, from its API, kept a few minutes per scope so opening a
// form doesn't call every provider.

const (
	// modelsFresh is how long a listing is kept; modelsRetry, one in
	// which a provider failed (a key may be added meanwhile).
	modelsFresh = 10 * time.Minute
	modelsRetry = time.Minute
)

// modelLists caches listings by scope ("" for the user's settings).
type modelLists struct {
	mu   sync.Mutex
	byID map[string]modelList
	// gen counts forget's calls: a listing made from settings since
	// changed isn't kept.
	gen int
}

type modelList struct {
	res     *pb.ListModelsResponse
	expires time.Time
}

// listModels asks the providers cfg configures for their models; a
// variable so tests needn't reach them.
var listModels = runtime.ListModels

func (h configService) ListModels(ctx context.Context, r req[pb.ListModelsRequest]) (*connect.Response[pb.ListModelsResponse], error) {
	dir, err := scope(r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	key := dir + "\x00" + strings.Join(r.Msg.Providers, ",") + "\x00" + strconv.FormatBool(r.Msg.ChatOnly) + strconv.FormatBool(r.Msg.Menu)
	if cached, gen, hit := h.s.models.get(key, r.Msg.Refresh); hit {
		return ok(cached)
	} else {
		cfg, err := loadScopedConfig(h.s.configDir, dir)
		if err != nil {
			return nil, invalid(err)
		}
		res, fresh := buildModelsResponse(ctx, cfg, r.Msg)
		h.s.models.put(key, gen, res, fresh)
		return ok(res)
	}
}

func (c *modelLists) get(key string, refresh bool) (*pb.ListModelsResponse, int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if l, kept := c.byID[key]; kept && !refresh && time.Now().Before(l.expires) {
		return l.res, c.gen, true
	}
	return nil, c.gen, false
}

func (c *modelLists) put(key string, gen int, res *pb.ListModelsResponse, fresh time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byID == nil {
		c.byID = map[string]modelList{}
	}
	if c.gen == gen { // else the settings changed as it listed
		c.byID[key] = modelList{res: res, expires: time.Now().Add(fresh)}
	}
}

func loadScopedConfig(configDir, dir string) (*config.Config, error) {
	if dir == "" {
		return config.Load(configDir)
	}
	return config.LoadWorkspace(configDir, dir)
}

func buildModelsResponse(ctx context.Context, cfg *config.Config, req *pb.ListModelsRequest) (*pb.ListModelsResponse, time.Duration) {
	res := &pb.ListModelsResponse{DefaultProvider: strings.ToLower(cfg.LLM.Provider)}
	if cfg.Enterprise.URL != "" {
		res.DefaultProvider = "enterprise" // its models are the models (spec_053_enterprise EN-20)
	}
	fresh := modelsFresh
	listed := listModels(ctx, cfg, req.Providers...)
	if req.ChatOnly {
		listed = runtime.ChatModels(listed)
		res.NotSetUp = runtime.NotSetUp(cfg, listed)
		if req.Menu {
			listed = runtime.MenuModels(cfg, listed, cfg.ModelName())
		}
	}
	for _, pm := range listed {
		p, hasErr := providerModelsMsg(pm)
		if hasErr {
			fresh = modelsRetry
		}
		res.Providers = append(res.Providers, p)
	}
	return res, fresh
}

func providerModelsMsg(pm runtime.ProviderModels) (*pb.ProviderModels, bool) {
	p := &pb.ProviderModels{Provider: pm.Provider, Note: pm.Note}
	if pm.Err != nil {
		p.Error = pm.Err.Error()
	}
	for _, m := range pm.Models {
		p.Ids = append(p.Ids, m.ID)
		lm := &pb.ListedModel{
			Id:               m.ID,
			DisplayName:      m.DisplayName,
			IsDefault:        m.Default,
			DeprecationDate:  m.DeprecationDate,
			ReplacementModel: m.ReplacementModel,
		}
		if c := m.Caps; c != nil {
			lm.Capabilities = &pb.ModelCapabilities{Tools: c.Tools, Images: c.Images, Thinking: c.Thinking, Context: int32(c.Context)}
		}
		if m.Price != nil {
			lm.HasPrice, lm.InputPerMtok, lm.OutputPerMtok = true, m.Price.InputPerMTok, m.Price.OutputPerMTok
		}
		p.Models = append(p.Models, lm)
	}
	return p, pm.Err != nil
}

// forget drops the listings, as when keys or providers change.
func (c *modelLists) forget() {
	c.mu.Lock()
	c.byID = nil
	c.gen++
	c.mu.Unlock()
}

// CheckApiKey lists the provider's models with a key that isn't saved:
// the scope's settings with the key in place of the provider's own
// (and its key command and sign-in set aside), so the answer is about
// the key alone.
func (h configService) CheckApiKey(ctx context.Context, r req[pb.CheckApiKeyRequest]) (*connect.Response[pb.CheckApiKeyResponse], error) {
	dir, err := scope(r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(r.Msg.Key)
	if key == "" {
		return nil, invalid(errors.New("no key to check"))
	}
	cfg, err := loadScopedConfig(h.s.configDir, dir)
	if err != nil {
		return nil, invalid(err)
	}
	switch r.Msg.Provider {
	case "gemini":
		g := &cfg.LLM.Gemini
		g.APIKey, g.APIKeyCommand, g.Auth = key, "", ""
	case "anthropic":
		a := &cfg.LLM.Anthropic
		a.APIKey, a.APIKeyCommand, a.Auth = key, "", ""
	case "openai":
		o := &cfg.LLM.OpenAI
		o.APIKey, o.APIKeyCommand = key, ""
	default:
		return nil, invalid(fmt.Errorf("provider %q takes no API key to check (gemini, anthropic or openai)", r.Msg.Provider))
	}
	listed := listModels(ctx, cfg, r.Msg.Provider)
	if len(listed) == 0 {
		return nil, apiError(connect.CodeInternal, "INTERNAL", fmt.Errorf("no listing for %s", r.Msg.Provider))
	}
	pm := listed[0]
	res := &pb.CheckApiKeyResponse{Works: pm.Err == nil}
	if pm.Err != nil {
		res.Error = pm.Err.Error()
	}
	for _, m := range pm.Models {
		res.Models = append(res.Models, m.ID)
	}
	return ok(res)
}
