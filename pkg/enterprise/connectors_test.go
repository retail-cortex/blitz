// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprise

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// EN-70 to EN-72: the shared connectors the person may use, a schema, a
// query's table as the service sends it, and the policy's refusal.
func TestSharedConnectors(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))

	list, err := c.SharedConnectors(ctx)
	require.NoError(t, err, "a service before them: none")
	assert.Empty(t, list)

	s.Shared = []map[string]any{{"name": "shop", "kind": "postgres", "description": "Orders", "read_only": true, "tables": []string{"public.orders*"}, "max_rows": 100}}
	s.SharedTables = map[string][]map[string]any{"shop": {{"name": "public.orders", "columns": []map[string]any{{"name": "id", "type": "integer"}}}}}
	s.SharedResults = map[string]map[string]any{"select id from orders": {"columns": []map[string]any{{"name": "id"}}, "rows": [][]any{{1}, {2}}, "total": 2}}
	list, err = c.SharedConnectors(ctx)
	require.NoError(t, err)
	assert.Equal(t, []SharedConnector{{Name: "shop", Kind: "postgres", Description: "Orders", ReadOnly: true, Tables: []string{"public.orders*"}, MaxRows: 100}}, list)

	tables, err := c.SharedSchema(ctx, "shop")
	require.NoError(t, err)
	require.Len(t, tables, 1)
	assert.Equal(t, "public.orders", tables[0].Name)
	assert.Equal(t, "integer", tables[0].Columns[0].Type)

	raw, err := c.SharedQuery(ctx, "shop", "select id from orders", 10)
	require.NoError(t, err)
	assert.JSONEq(t, `{"columns":[{"name":"id"}],"rows":[[1],[2]],"total":2}`, string(raw))
	assert.Equal(t, []string{"shop: select id from orders"}, s.SharedAsked)

	_, err = c.SharedQuery(ctx, "crm", "select 1", 0)
	ref, ok := errors.AsType[*Refusal](err)
	require.True(t, ok)
	assert.Equal(t, 403, ref.Status)
	assert.Contains(t, ref.Message, "the organization's policy decides it")
	_, err = c.SharedQuery(ctx, "shop", "select nope", 0)
	assert.ErrorContains(t, err, "relation does not exist")
}

// EN-76: where the person consents to connectors querying as them, and
// forgetting it; a service that can't says so.
func TestConnectorConsent(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	_, _, err := c.ConnectorConsent(ctx)
	assert.Error(t, err, "not signed in")
	assert.Error(t, c.RevokeConnectorConsent(ctx))
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))

	_, _, err = c.ConnectorConsent(ctx)
	assert.ErrorIs(t, err, ErrNoConsent)

	s.ConsentURL, s.Consented = "https://accounts.google.com/o/oauth2/auth?x", true
	u, done, err := c.ConnectorConsent(ctx)
	require.NoError(t, err)
	assert.Equal(t, s.ConsentURL, u)
	assert.True(t, done)

	require.NoError(t, c.RevokeConnectorConsent(ctx))
	_, done, err = c.ConnectorConsent(ctx)
	require.NoError(t, err)
	assert.False(t, done)
}

// EN-75: SignedHTTP sends the person's access token, through the default
// transport when the client's HTTP has none; signed out, nothing is sent.
func TestSignedHTTP(t *testing.T) {
	_, s, _, store, _ := setup(t)
	ctx := context.Background()
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { auth = r.Header.Get("Authorization") }))
	t.Cleanup(srv.Close)
	c := New(s.URL, store, Options{HTTP: &http.Client{}})
	_, err := c.SignedHTTP().Get(srv.URL)
	require.Error(t, err, "signed out")
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	res, err := c.SignedHTTP().Get(srv.URL)
	require.NoError(t, err)
	res.Body.Close()
	assert.True(t, strings.HasPrefix(auth, "Bearer "), auth)
}
