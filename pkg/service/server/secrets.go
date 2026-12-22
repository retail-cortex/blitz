// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/secrets"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The user's secrets (spec_039_secrets), for Settings › Resources › Secrets and a
// workspace's settings: names listed, values only ever written.

// secretScope is the vault and scope a request's workspace names.
func (h configService) secretScope(workspace string) (string, error) {
	dir, err := scope(workspace)
	if err != nil {
		return "", err
	}
	return config.SecretScope(h.s.configDir, dir), nil
}

func (h configService) ListSecrets(_ context.Context, r req[pb.ListSecretsRequest]) (*connect.Response[pb.ListSecretsResponse], error) {
	sc, err := h.secretScope(r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	vault := config.Vault(h.s.configDir)
	list, err := vault.List(sc)
	if err != nil {
		return nil, err
	}
	out := &pb.ListSecretsResponse{Store: vault.Store.Kind(), Prefix: secrets.URN(sc, "")}
	for _, e := range list {
		out.Secrets = append(out.Secrets, &pb.Secret{Key: e.Key, Updated: timestamppb.New(e.Updated)})
	}
	return ok(out)
}

func (h configService) SetSecret(_ context.Context, r req[pb.SetSecretRequest]) (*connect.Response[pb.SetSecretResponse], error) {
	sc, err := h.secretScope(r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if err := config.Vault(h.s.configDir).Set(sc, r.Msg.Key, r.Msg.Value); err != nil {
		return nil, invalid(err)
	}
	return ok(&pb.SetSecretResponse{})
}

func (h configService) DeleteSecret(_ context.Context, r req[pb.DeleteSecretRequest]) (*connect.Response[pb.DeleteSecretResponse], error) {
	sc, err := h.secretScope(r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if err := config.Vault(h.s.configDir).Delete(sc, r.Msg.Key); err != nil {
		return nil, err
	}
	return ok(&pb.DeleteSecretResponse{})
}
