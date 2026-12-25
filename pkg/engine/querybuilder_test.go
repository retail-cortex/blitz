// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/connectors"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/secrets"
)

// The query builder reads the connection's schema and gives it, with what
// the user is looking for, to the sql skill; its reply is the draft,
// nothing saved.
func TestDraftConnectorQuery(t *testing.T) {
	secrets.SetDefault(&secrets.Memory{})
	ctx := context.Background()
	w := openTest(t)
	llm := &promptLLM{reply: `{"name": "Quick Recipes", "description": "Recipes ready in under some minutes", "statement": "SELECT name FROM recipes WHERE minutes < $1 ORDER BY minutes LIMIT 10", "params": [{"name": "minutes", "type": "integer", "description": "At most"}], "notes": ["minutes is the cooking time"]}`}
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) { return llm, nil }
	c := kitchen(t)
	c.Description = "Our recipes"
	d, err := w.DraftConnectorQuery(ctx, c, nil, "recipes that are quick to make")
	require.NoError(t, err)
	require.Empty(t, d.Problem)
	assert.Equal(t, 1, d.Tables)
	assert.Equal(t, "quick_recipes", d.Query.Name)
	assert.Equal(t, "SELECT name FROM recipes WHERE minutes < $1 ORDER BY minutes LIMIT 10", d.Query.Statement)
	assert.Equal(t, []connectors.Param{{Name: "minutes", Type: "integer", Description: "At most"}}, d.Query.Params)
	assert.Equal(t, []string{"minutes is the cooking time"}, d.Notes)
	require.Len(t, llm.prompts, 1)
	for _, want := range []string{"kitchen (SQLite)", "Our recipes", "Dialect: SQLite", "$1, $2", "read-only", "Tool names taken: execute_sql, list_tables, count", "recipes\n  name TEXT\n  minutes INTEGER", "quick to make"} {
		assert.Contains(t, llm.prompts[0], want)
	}
	require.Len(t, llm.systems, 1)
	assert.Contains(t, llm.systems[0], "Writing a SQL query from a schema")

	llm.err = errors.New("quota exceeded")
	d, err = w.DraftConnectorQuery(ctx, c, nil, "x")
	require.NoError(t, err)
	assert.Contains(t, d.Problem, "quota exceeded")
	assert.Equal(t, 1, d.Tables)

	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) { return nil, errors.New("no key") }
	d, err = w.DraftConnectorQuery(ctx, c, nil, "x")
	require.NoError(t, err)
	assert.Contains(t, d.Problem, "no key")
}

// No table read is the draft's problem, before any model is asked; a
// connection that can't have a query builder is refused.
func TestDraftConnectorQueryRefuses(t *testing.T) {
	secrets.SetDefault(&secrets.Memory{})
	ctx := context.Background()
	w := openTest(t)
	llm := &promptLLM{reply: "{}"}
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) { return llm, nil }

	empty := filepath.Join(t.TempDir(), "empty.db")
	db, err := sql.Open("sqlite3", empty)
	require.NoError(t, err)
	_, err = db.Exec("PRAGMA user_version = 1")
	require.NoError(t, err)
	require.NoError(t, db.Close())
	c := kitchen(t)
	c.Settings = map[string]string{"database": empty}
	d, err := w.DraftConnectorQuery(ctx, c, nil, "anything")
	require.NoError(t, err)
	assert.Contains(t, d.Problem, "no tables")
	assert.Empty(t, llm.prompts, "the model isn't asked")

	_, err = w.DraftConnectorQuery(ctx, c, nil, " ")
	assert.ErrorContains(t, err, "say what")
	_, err = w.DraftConnectorQuery(ctx, connectors.Connection{Name: "raw", Category: "databases", Custom: true}, nil, "x")
	assert.ErrorIs(t, err, ErrNoQueryBuilder)
	_, err = w.DraftConnectorQuery(ctx, connectors.Connection{Name: "x", Category: "email"}, nil, "x")
	assert.ErrorIs(t, err, connectors.ErrUnknown)
}

// The skill's reply becomes a query the form can take.
func TestParseQueryDraft(t *testing.T) {
	cat := connectors.Load("", "")
	pg, _ := cat.Kind("postgres")
	bq, _ := cat.Kind("bigquery")
	conn := connectors.Connection{Name: "shop", Queries: []connectors.Query{{Name: "orders"}}}
	for _, tc := range []struct {
		name    string
		kind    connectors.Kind
		reply   string
		want    connectors.Query
		notes   []string
		problem string
	}{
		{name: "fenced", kind: pg, reply: "```json\n{\"name\": \"top\", \"description\": \"d\", \"statement\": \"SELECT 1\"}\n```", want: connectors.Query{Name: "top", Description: "d", Statement: "SELECT 1"}},
		{name: "a name taken, a tool's or a query's", kind: pg, reply: `{"name": "orders", "statement": "SELECT 1"}`, want: connectors.Query{Name: "orders_2", Statement: "SELECT 1"}},
		{name: "a ready-made tool's name", kind: pg, reply: `{"name": "list_tables", "statement": "SELECT 1"}`, want: connectors.Query{Name: "list_tables_2", Statement: "SELECT 1"}},
		{name: "no name", kind: pg, reply: `{"name": "42!", "statement": "SELECT 1"}`, want: connectors.Query{Name: "query", Statement: "SELECT 1"}},
		{name: "a long name", kind: pg, reply: `{"name": "` + strings.Repeat("ab", 30) + `", "statement": "SELECT 1"}`, want: connectors.Query{Name: strings.Repeat("ab", 18), Statement: "SELECT 1"}},
		{name: "positional parameters filled and trimmed", kind: pg, reply: `{"name": "q", "statement": "SELECT $1, $2", "params": [{"name": "A", "type": "date"}]}`,
			want: connectors.Query{Name: "q", Statement: "SELECT $1, $2", Params: []connectors.Param{{Name: "a", Type: "string"}, {Name: "p2", Type: "string"}}}, notes: []string{"$2 had no parameter: added as text"}},
		{name: "extra positional ones dropped", kind: pg, reply: `{"name": "q", "statement": "SELECT 1", "params": [{"name": "a", "type": "integer"}, {"name": "a", "type": "integer"}]}`,
			want: connectors.Query{Name: "q", Statement: "SELECT 1"}},
		{name: "named parameters", kind: bq, reply: `{"name": "q", "statement": "SELECT * FROM t WHERE d = @day AND s = @Shop AND e = @day", "params": [{"name": "day", "type": "string", "description": "When"}]}`,
			want: connectors.Query{Name: "q", Statement: "SELECT * FROM t WHERE d = @day AND s = @Shop AND e = @day", Params: []connectors.Param{{Name: "day", Type: "string", Description: "When"}, {Name: "shop", Type: "string"}}}, notes: []string{"@shop had no parameter: added as text"}},
		{name: "a write", kind: pg, reply: `{"name": "wipe", "statement": "DELETE FROM orders"}`, want: connectors.Query{Name: "wipe", Statement: "DELETE FROM orders"}, notes: []string{"It may write: a read-only connection refuses it, and it asks before it runs."}},
		{name: "the skill can't", kind: pg, reply: `{"problem": "no table holds refunds"}`, problem: "no table holds refunds"},
		{name: "not JSON", kind: pg, reply: "Here you go: SELECT 1", problem: "wasn't a query"},
		{name: "no statement", kind: pg, reply: `{"name": "q"}`, problem: "wasn't a query"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := parseQueryDraft(tc.reply, tc.kind, conn)
			if tc.problem != "" {
				assert.Contains(t, d.Problem, tc.problem)
				return
			}
			assert.Empty(t, d.Problem)
			assert.Equal(t, tc.want, d.Query)
			assert.Equal(t, tc.notes, d.Notes)
		})
	}
}

// The prompt says how parameters are written in the connection's dialect,
// and a kind with no queries keeps the parameters as given.
func TestQueryPromptAndPlaceholders(t *testing.T) {
	cat := connectors.Load("", "")
	bq, _ := cat.Kind("bigquery")
	prompt := queryPrompt(bq, connectors.Connection{Name: "sales"}, nil, "x")
	assert.Contains(t, prompt, "Parameters: by name, @name")
	assert.Contains(t, prompt, "Dialect: GoogleSQL")
	assert.NotContains(t, prompt, "read-only")
	params := []connectors.Param{{Name: "a", Type: "string"}}
	got, notes := matchPlaceholders(connectors.Kind{}, "SELECT $1, $2", params, nil)
	assert.Equal(t, params, got)
	assert.Empty(t, notes)
}

// A draft needs the sql skill: without it, it says so.
func TestDraftWithoutTheSkill(t *testing.T) {
	cat := connectors.Load("", "")
	_, err := draftQuery(context.Background(), queryBuilder{catalog: cat, redact: func(s string) string { return s }, skill: func() (*skills.Skill, bool) { return nil, false }}, connectors.Connection{Name: "k", Category: "databases", Kind: "sqlite"}, "x")
	assert.ErrorContains(t, err, "the sql skill isn't there")
}

// loadQuerySkillContent reads references/connector-query.md when present and
// falls back to s.Content for custom overrides; a legacy workspace sql-query
// skill still takes precedence in DraftConnectorQuery.
func TestLoadQuerySkillContentAndLegacyOverride(t *testing.T) {
	assert.Empty(t, loadQuerySkillContent(nil))
	assert.Equal(t, "custom body", loadQuerySkillContent(&skills.Skill{Content: "custom body"}))

	p, err := skills.NewProvider()
	require.NoError(t, err)
	sqlSkill, ok := p.Get(SQLSkill)
	require.True(t, ok)
	got := loadQuerySkillContent(sqlSkill)
	assert.Contains(t, got, "Writing a SQL query from a schema")
	assert.Contains(t, got, "named CTEs")

	secrets.SetDefault(&secrets.Memory{})
	w := openTest(t)
	legacyDir := filepath.Join(w.Dir(), ".agents", "skills", "sql-query")
	require.NoError(t, os.MkdirAll(legacyDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(legacyDir, "SKILL.md"), []byte("---\nname: sql-query\ndescription: Custom SQL rules\n---\nCUSTOM LEGACY SQL RULES\n"), 0o644))
	require.NoError(t, w.skills.DiscoverExternal([]string{filepath.Join(w.Dir(), ".agents", "skills")}))

	llm := &promptLLM{reply: `{"name": "q", "statement": "SELECT name FROM recipes LIMIT 5"}`}
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) { return llm, nil }
	c := kitchen(t)
	d, err := w.DraftConnectorQuery(context.Background(), c, nil, "recipes")
	require.NoError(t, err)
	assert.Empty(t, d.Problem)
	require.Len(t, llm.systems, 1)
	assert.Contains(t, llm.systems[0], "CUSTOM LEGACY SQL RULES")
}

// The schema is a table a line, its columns under it, cut when it's too
// long.
func TestSchemaText(t *testing.T) {
	tables := []connectors.Table{
		{Name: "public.orders", About: "Every order", Columns: []connectors.Column{{Name: "id", Type: "integer"}, {Name: "total", Type: "numeric", About: "In dollars"}}},
		{Name: "public.customers", Columns: []connectors.Column{{Name: "id", Type: "integer"}}},
	}
	assert.Equal(t, "public.orders -- Every order\n  id integer\n  total numeric -- In dollars\npublic.customers\n  id integer\n", schemaText(tables, 1000))
	assert.Equal(t, "public.orders -- Every order\n  id integer\n  total numeric -- In dollars\n(and 1 more tables)\n", schemaText(tables, 80))
}
