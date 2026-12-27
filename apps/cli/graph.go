// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/apps/cli/internal/tui"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/spf13/cobra"
)

type graphOptions struct {
	namespace string
	urn       string
	target    string
	relation  string
	mode      string
	depth     int
	budget    int
	json      bool
}

func newGraphCommand(g *globalFlags) *cobra.Command {
	var o graphOptions
	cmd := &cobra.Command{
		Use:   "graph <overview|query|neighbors|path|community> [args]",
		Short: "Explore the workspace knowledge graph",
		Long: `Query the workspace knowledge graph for architectural overviews, subgraphs,
symbol/doc neighbors, shortest paths, or community members. Pass --namespace or
--urn to query a trusted plugin's isolated knowledge graph.`,
		RunE: func(cmd *cobra.Command, args []string) error { return runGraph(cmd, g, o, args) },
	}
	f := cmd.Flags()
	f.StringVar(&o.namespace, "namespace", "", "URN namespace to query (e.g. urn:blitz:plugins:gmail); omitted defaults strictly to workspace")
	f.StringVar(&o.urn, "urn", "", "Alias for --namespace")
	f.StringVar(&o.target, "target", "", "Destination node query for path, or fallback seed for neighbors")
	f.StringVar(&o.relation, "relation", "", "Filter edges by relation name (for neighbors)")
	f.StringVar(&o.mode, "mode", "", "Traversal strategy for query: bfs or dfs")
	f.IntVar(&o.depth, "depth", 0, "Maximum traversal hops")
	f.IntVar(&o.budget, "budget", 0, "Maximum response token budget (default 1000)")
	f.BoolVar(&o.json, "json", false, "Print the result as JSON")
	return cmd
}

func parseGraphArgs(o graphOptions, args []string) (api.GraphQuery, error) {
	ns := strings.TrimSpace(o.namespace)
	urnFlag := strings.TrimSpace(o.urn)
	if ns != "" && urnFlag != "" && ns != urnFlag {
		return api.GraphQuery{}, withCode(exitUsage, fmt.Errorf("--namespace (%q) and --urn (%q) cannot specify different values", ns, urnFlag))
	}
	if ns == "" {
		ns = urnFlag
	}
	q := api.GraphQuery{
		Namespace:   ns,
		Target:      o.target,
		Relation:    o.relation,
		Mode:        o.mode,
		Depth:       o.depth,
		TokenBudget: o.budget,
	}
	if len(args) == 0 {
		q.Operation = "overview"
		return q, nil
	}
	switch args[0] {
	case "overview", "query", "neighbors", "path", "community":
		q.Operation = args[0]
		rest := args[1:]
		switch q.Operation {
		case "path":
			if len(rest) >= 1 {
				q.Query = rest[0]
			}
			if len(rest) >= 2 && q.Target == "" {
				q.Target = strings.Join(rest[1:], " ")
			}
		case "community":
			if len(rest) >= 1 {
				id, err := strconv.Atoi(rest[0])
				if err != nil {
					return api.GraphQuery{}, withCode(exitUsage, fmt.Errorf("invalid community ID %q: %w", rest[0], err))
				}
				q.CommunityID = id
			}
		default:
			q.Query = strings.Join(rest, " ")
		}
	default:
		q.Operation = "query"
		q.Query = strings.Join(args, " ")
	}
	return q, nil
}

func runGraph(cmd *cobra.Command, g *globalFlags, o graphOptions, args []string) error {
	q, err := parseGraphArgs(o, args)
	if err != nil {
		return err
	}
	cfg, err := loadConfig(g)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	out := cmd.OutOrStdout()
	warn := func(s string) { fmt.Fprintln(cmd.ErrOrStderr(), s) }
	opened := time.Now()
	b, _, remote, err := openBackend(ctx, cfg, backendOptions{trustProject: g.trustProject, flags: g}, warn)
	if err != nil {
		return err
	}
	defer b.Close()

	if !strings.HasPrefix(strings.ToLower(q.Namespace), "urn:blitz:plugins:") {
		since := opened
		if remote {
			since = time.Time{}
		}
		if err := tui.WaitIndexed(ctx, b, since, searchWait); err != nil {
			if errors.Is(err, api.ErrSearchDisabled) {
				return api.ErrGraphDisabled
			}
			return err
		}
	}
	res, err := b.QueryGraph(ctx, q)
	if err != nil {
		return err
	}
	if o.json {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	var buf strings.Builder
	tui.PrintGraphResult(&buf, res)
	text := buf.String()
	if !stdoutIsTerminal() {
		text = ansiRE.ReplaceAllString(text, "")
	}
	_, err = io.WriteString(out, text)
	return err
}
