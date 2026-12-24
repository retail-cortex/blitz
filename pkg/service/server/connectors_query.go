// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/engine/connectors"
	"github.com/retail-cortex/blitz/pkg/engine/datatable"
	"github.com/retail-cortex/blitz/pkg/redact"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

func parseConnectorQueryRun(m *pb.RunConnectorQueryRequest) (connectors.QueryRun, error) {
	run := connectors.QueryRun{Query: m.Query, Statement: m.Statement, MaxRows: int(m.MaxRows), ReadOnly: m.ReadOnly}
	var err error
	if run.Query != "" {
		run.Named, err = argsOf(m.ParamsJson)
	} else {
		run.Params, err = paramsOf(m.ParamsJson)
	}
	return run, err
}

func runNamedDataQuery(ctx context.Context, w *workspace, name string, run connectors.QueryRun) (*connect.Response[pb.RunConnectorQueryResponse], error) {
	t, err := w.RunDataQuery(ctx, api.DataQuery{
		Connection: name, Query: run.Query, Named: run.Named,
		Statement: run.Statement, Params: run.Params, MaxRows: run.MaxRows,
	})
	if err != nil {
		return ok(&pb.RunConnectorQueryResponse{Problem: redact.Mask(err.Error())})
	}
	return ok(&pb.RunConnectorQueryResponse{Table: apiTableMsg(t)})
}

func runTableQueryResponse(t datatable.Table, err error) (*connect.Response[pb.RunConnectorQueryResponse], error) {
	if err != nil {
		return ok(&pb.RunConnectorQueryResponse{Problem: redact.Mask(err.Error())})
	}
	table, err := dataTableMsg(t)
	if err != nil {
		return nil, err
	}
	return ok(&pb.RunConnectorQueryResponse{Table: table})
}

func (h workspaceService) RunConnectorQuery(ctx context.Context, r req[pb.RunConnectorQueryRequest]) (*connect.Response[pb.RunConnectorQueryResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if r.Msg.Connection == nil && r.Msg.ConnectionName == "" {
		return nil, invalid(errors.New("connection or connection_name is required"))
	}
	run, err := parseConnectorQueryRun(r.Msg)
	if err != nil {
		return ok(&pb.RunConnectorQueryResponse{Problem: err.Error()})
	}
	if r.Msg.Connection == nil { // by name, as the CLI asks (DAT-45)
		return runNamedDataQuery(ctx, w, r.Msg.ConnectionName, run)
	}
	if r.Msg.Connection.GetScope() == connectors.ScopeOrgShared {
		// The organization's: its service runs it (spec_053 EN-72).
		if run.Query != "" || len(run.Params) > 0 {
			return ok(&pb.RunConnectorQueryResponse{Problem: "your organization's connectors take a statement, without saved queries or parameters"})
		}
		t, err := w.RunOrgQuery(ctx, r.Msg.Connection.GetName(), run.Statement, run.MaxRows)
		return runTableQueryResponse(t, err)
	}
	t, err := w.RunConnectorQuery(ctx, connectorOf(r.Msg.Connection), r.Msg.SecretValues, run)
	return runTableQueryResponse(t, err)
}

// paramsOf is a statement's parameters, a JSON array ("" for none); whole
// numbers stay whole.
func paramsOf(text string) ([]any, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var params []any
	if err := d.Decode(&params); err != nil {
		return nil, fmt.Errorf("the parameters aren't a JSON array: %w", err)
	}
	for i, p := range params {
		if n, ok := p.(json.Number); ok {
			if v, err := n.Int64(); err == nil {
				params[i] = v
			} else if f, err := n.Float64(); err == nil {
				params[i] = f
			}
		}
	}
	return params, nil
}

// dataTableMsg is a query's result for the API, its values masked.
func dataTableMsg(t datatable.Table) (*pb.DataTable, error) {
	rows, err := json.Marshal(t.Rows)
	if err != nil {
		return nil, err
	}
	out := &pb.DataTable{RowsJson: redact.Mask(string(rows)), Total: int32(t.Total), Truncated: t.Truncated, Markdown: redact.Mask(t.Markdown(0))}
	for _, c := range t.Columns {
		out.Columns = append(out.Columns, &pb.DataColumn{Name: c.Name, Description: c.Description, Type: c.Type, Length: c.Length, DbType: c.DBType, Nullable: c.Nullable})
	}
	return out, nil
}

// apiTableMsg is t (already masked) as the API carries it.
func apiTableMsg(t api.DataTable) *pb.DataTable {
	rows, _ := json.Marshal(t.Rows) // what DataTableFrom read from JSON
	out := &pb.DataTable{RowsJson: string(rows), Total: int32(t.Total), Truncated: t.Truncated, Markdown: t.Markdown}
	for _, c := range t.Columns {
		out.Columns = append(out.Columns, &pb.DataColumn{Name: c.Name, Description: c.Description, Type: c.Type, Length: c.Length, DbType: c.DBType, Nullable: c.Nullable})
	}
	return out
}

func (h workspaceService) ListDataConnections(ctx context.Context, r req[pb.ListDataConnectionsRequest]) (*connect.Response[pb.ListDataConnectionsResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	conns, err := w.DataConnections(ctx)
	if err != nil {
		return nil, err
	}
	out := &pb.ListDataConnectionsResponse{}
	for _, c := range conns {
		dc := &pb.DataConnection{Name: c.Name, Kind: c.Kind, ReadOnly: c.ReadOnly, On: c.On, Trusted: c.Trusted, Problem: redact.Mask(c.Problem), Org: c.Org}
		for _, q := range c.Queries {
			dc.Queries = append(dc.Queries, &pb.DataQueryInfo{Name: q.Name, Description: q.Description, Params: q.Params})
		}
		out.Connections = append(out.Connections, dc)
	}
	return ok(out)
}

func (h workspaceService) DraftConnectorQuery(ctx context.Context, r req[pb.DraftConnectorQueryRequest]) (*connect.Response[pb.DraftConnectorQueryResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	d, err := draftIn(ctx, w.ConnectorSet(), r.Msg.Connection, r.Msg.SecretValues, r.Msg.Request)
	if err != nil {
		return nil, err
	}
	return ok(d)
}

func (h workspaceService) RunBlitzCommand(ctx context.Context, r req[pb.RunBlitzCommandRequest]) (*connect.Response[pb.RunBlitzCommandResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	var args map[string]any
	if s := strings.TrimSpace(r.Msg.ArgsJson); s != "" {
		if err := json.Unmarshal([]byte(s), &args); err != nil {
			return nil, invalid(fmt.Errorf("args: %w", err))
		}
	}
	run, err := w.RunBlitzCommand(ctx, r.Msg.Command, args, r.Msg.Confirm, r.Msg.Secrets)
	if err != nil {
		return nil, invalid(err)
	}
	out := &pb.RunBlitzCommandResponse{Help: run.Help, Confirm: run.Confirm, Diff: run.Diff, Asks: run.Asks}
	if run.Result != nil {
		b, err := json.Marshal(run.Result)
		if err != nil {
			return nil, err
		}
		out.ResultJson = string(b)
	}
	return ok(out)
}
