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

package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/i18n"
)

// cmdSI handles /si for SIFT recursive self-improvement configuration,
// cost/model recommendations, execution, diff review, and human-gated apply
// (.agents/specs/016 SIFT-12..SIFT-16).
func cmdSI(ctx context.Context, args []string, app *App) {
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "recommend":
			siRecommend(ctx, args[1:], app)
			return
		case "run":
			siRun(ctx, args[1:], app)
			return
		case "stop":
			siStop(ctx, args[1:], app)
			return
		case "results":
			siResults(ctx, args[1:], app)
			return
		case "diff":
			siDiff(ctx, args[1:], app)
			return
		case "apply":
			siApply(ctx, args[1:], app)
			return
		}
	}

	cur, ok := app.Workspace.ActiveSession()
	if !ok {
		fmt.Printf("%s%s%s\n", Yellow, i18n.T("si.no_session"), Reset)
		return
	}
	s, err := app.Workspace.SessionSelfImprove(ctx, cur.ID)
	if err != nil {
		fmt.Printf("%s✗ %s%s\n", Red, i18n.T("si.failed", "error", safe(err.Error())), Reset)
		return
	}
	next, changed, valid := parseSISettings(args, s)
	if !valid {
		fmt.Printf("%s%s%s\n", Yellow, i18n.T("si.usage"), Reset)
		return
	}
	color := ""
	if changed {
		if s, err = app.Workspace.SetSessionSelfImprove(ctx, cur.ID, next); err != nil {
			fmt.Printf("%s✗ %s%s\n", Red, i18n.T("si.failed", "error", safe(err.Error())), Reset)
			return
		}
		color = Green
	}
	fmt.Printf("%s%s%s\n", color, siStatus(s), Reset)
}

func parseSISettings(args []string, cur api.SelfImproveSettings) (api.SelfImproveSettings, bool, bool) {
	next := cur
	clearOrValue := func(v string) string {
		switch strings.ToLower(v) {
		case "auto", "default", "clear":
			return ""
		default:
			return v
		}
	}
	for i := 0; i < len(args); i++ {
		switch strings.ToLower(args[i]) {
		case "status":
		case "on":
			next.Enabled = true
		case "off":
			next.Enabled = false
		case "nudge":
			if i+1 >= len(args) || (args[i+1] != "on" && args[i+1] != "off") {
				return cur, false, false
			}
			i++
			next.Nudge = args[i] == "on"
		case "skills":
			if i+1 >= len(args) || (args[i+1] != "on" && args[i+1] != "off") {
				return cur, false, false
			}
			i++
			next.UseSkillRubrics = args[i] == "on"
		case "budget":
			if i+1 >= len(args) {
				return cur, false, false
			}
			i++
			v, err := strconv.ParseFloat(args[i], 64)
			if err != nil || v <= 0 {
				return cur, false, false
			}
			next.MaxCostUSD = v
		case "coding":
			if i+1 >= len(args) {
				return cur, false, false
			}
			i++
			next.CodingModel = clearOrValue(args[i])
		case "expand":
			if i+1 >= len(args) {
				return cur, false, false
			}
			i++
			next.ExpandModel = clearOrValue(args[i])
		case "judge":
			if i+1 >= len(args) {
				return cur, false, false
			}
			i++
			next.JudgeModel = clearOrValue(args[i])
		case "frontier-judge":
			if i+1 >= len(args) {
				return cur, false, false
			}
			i++
			next.FrontierJudgeModel = clearOrValue(args[i])
		case "nodes":
			if i+1 >= len(args) {
				return cur, false, false
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return cur, false, false
			}
			next.MaxNodes = n
		case "targets":
			if i+1 >= len(args) {
				return cur, false, false
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 || n > 10 {
				return cur, false, false
			}
			next.MaxComparisons = n
		case "trials":
			if i+1 >= len(args) {
				return cur, false, false
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return cur, false, false
			}
			next.ConsistencyTrials = n
		case "timeout":
			if i+1 >= len(args) {
				return cur, false, false
			}
			i++
			if d, err := time.ParseDuration(args[i]); err != nil || d <= 0 {
				return cur, false, false
			}
			next.MaxWallTime = args[i]
		default:
			return cur, false, false
		}
	}
	return next, next != cur, true
}

func siStatus(s api.SelfImproveSettings) string {
	onOff := func(b bool) string {
		if b {
			return i18n.T("si.on")
		}
		return i18n.T("si.off")
	}
	orAuto := func(v string) string {
		if v == "" {
			return i18n.T("si.auto")
		}
		return safe(v)
	}
	return i18n.T("si.status",
		"state", onOff(s.Enabled),
		"nudge", onOff(s.Nudge),
		"skills", onOff(s.UseSkillRubrics),
		"budget", fmt.Sprintf("%.2f", s.MaxCostUSD),
		"nodes", strconv.Itoa(s.MaxNodes),
		"comparisons", strconv.Itoa(s.MaxComparisons),
		"trials", strconv.Itoa(s.ConsistencyTrials),
		"coding", orAuto(s.CodingModel),
		"expand", orAuto(s.ExpandModel),
		"judge", orAuto(s.JudgeModel),
		"frontier", orAuto(s.FrontierJudgeModel),
	)
}

func parseSIRunArgs(args []string) (api.SelfImproveStartRequest, bool) {
	req := api.SelfImproveStartRequest{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		low := strings.ToLower(a)
		switch low {
		case "budget":
			if i+1 >= len(args) {
				return req, false
			}
			i++
			v, err := strconv.ParseFloat(args[i], 64)
			if err != nil || v <= 0 {
				return req, false
			}
			req.Settings.MaxCostUSD = v
		case "nodes":
			if i+1 >= len(args) {
				return req, false
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return req, false
			}
			req.Settings.MaxNodes = n
		case "targets":
			if i+1 >= len(args) {
				return req, false
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 || n > 10 {
				return req, false
			}
			req.Settings.MaxComparisons = n
		case "trials":
			if i+1 >= len(args) {
				return req, false
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return req, false
			}
			req.Settings.ConsistencyTrials = n
		case "coding":
			if i+1 >= len(args) {
				return req, false
			}
			i++
			req.Settings.CodingModel = args[i]
		case "expand":
			if i+1 >= len(args) {
				return req, false
			}
			i++
			req.Settings.ExpandModel = args[i]
		case "judge":
			if i+1 >= len(args) {
				return req, false
			}
			i++
			req.Settings.JudgeModel = args[i]
		case "frontier-judge":
			if i+1 >= len(args) {
				return req, false
			}
			i++
			req.Settings.FrontierJudgeModel = args[i]
		case "allow":
			if i+1 >= len(args) {
				return req, false
			}
			i++
			for _, p := range strings.Split(args[i], ",") {
				if p = strings.TrimSpace(p); p != "" {
					req.AllowPaths = append(req.AllowPaths, p)
				}
			}
		case "easy":
			if i+1 >= len(args) {
				return req, false
			}
			i++
			req.EasyCmd = args[i]
		case "eval":
			if i+1 >= len(args) {
				return req, false
			}
			i++
			req.EvalCmd = args[i]
			if req.Mode == "" {
				req.Mode = "code"
			}
		case "mode":
			if i+1 >= len(args) {
				return req, false
			}
			i++
			req.Mode = strings.ToLower(args[i])
		default:
			if req.Target == "" {
				req.Target = a
			} else {
				return req, false
			}
		}
	}
	return req, true
}

func siRecommend(ctx context.Context, args []string, app *App) {
	req, ok := parseSIRunArgs(args)
	if !ok {
		fmt.Printf("%s%s%s\n", Yellow, i18n.T("si.usage"), Reset)
		return
	}
	var sessionID string
	if cur, has := app.Workspace.ActiveSession(); has {
		sessionID = cur.ID
	}
	rec, err := app.Workspace.RecommendSelfImprove(ctx, api.SelfImproveRecommendRequest{
		SessionID: sessionID,
		Target:    req.Target,
		Mode:      req.Mode,
		Overrides: req.Settings,
	})
	if err != nil {
		fmt.Printf("%s✗ %s%s\n", Red, i18n.T("si.failed", "error", safe(err.Error())), Reset)
		return
	}
	fmt.Println(i18n.T("si.recommend_header",
		"target", safe(rec.Target), "mode", safe(rec.Mode),
		"coding", safe(rec.CodingModel), "expand", safe(rec.ExpandModel), "judge", safe(rec.JudgeModel)))
	fmt.Println(i18n.T("si.recommend_cost",
		"total", fmt.Sprintf("%.2f", rec.EstTotalUSD),
		"expand", fmt.Sprintf("%.2f", rec.EstExpandUSD),
		"judge", fmt.Sprintf("%.2f", rec.EstJudgeUSD),
		"eval", fmt.Sprintf("%.2f", rec.EstEvalUSD),
		"budget", fmt.Sprintf("%.2f", rec.MaxCostUSD),
		"nodes", strconv.Itoa(rec.MaxNodes),
		"comparisons", strconv.Itoa(rec.MaxComparisons),
		"trials", strconv.Itoa(rec.ConsistencyTrials)))
	for _, p := range rec.Presets {
		fmt.Println(i18n.T("si.recommend_preset",
			"name", safe(p.Name),
			"nodes", strconv.Itoa(p.MaxNodes),
			"comparisons", strconv.Itoa(p.MaxComparisons),
			"trials", strconv.Itoa(p.ConsistencyTrials),
			"est", fmt.Sprintf("%.2f", p.EstCostUSD),
			"budget", fmt.Sprintf("%.2f", p.MaxCostUSD)))
	}
	for _, w := range rec.Warnings {
		fmt.Printf("%s%s%s\n", Yellow, i18n.T("si.warning", "warning", safe(w)), Reset)
	}
	fmt.Printf("%s%s%s\n", Dim, i18n.T("si.recommend_cmd", "command", safe(rec.Command)), Reset)
}

func siRun(ctx context.Context, args []string, app *App) {
	req, ok := parseSIRunArgs(args)
	if !ok {
		fmt.Printf("%s%s%s\n", Yellow, i18n.T("si.usage"), Reset)
		return
	}
	if cur, has := app.Workspace.ActiveSession(); has {
		req.SessionID = cur.ID
	}
	rec, err := app.Workspace.RecommendSelfImprove(ctx, api.SelfImproveRecommendRequest{
		SessionID: req.SessionID,
		Target:    req.Target,
		Mode:      req.Mode,
		Overrides: req.Settings,
	})
	if err != nil {
		fmt.Printf("%s✗ %s%s\n", Red, i18n.T("si.failed", "error", safe(err.Error())), Reset)
		return
	}
	fmt.Printf("%s%s%s\n", Cyan, i18n.T("si.starting",
		"target", safe(rec.Target), "mode", safe(rec.Mode),
		"budget", fmt.Sprintf("%.2f", rec.MaxCostUSD),
		"nodes", strconv.Itoa(rec.MaxNodes),
		"coding", safe(rec.CodingModel), "expand", safe(rec.ExpandModel), "judge", safe(rec.JudgeModel)), Reset)

	res, err := app.Workspace.StartSelfImprove(ctx, req, func(run api.SelfImproveRun) {
		var bestAcc float64
		for _, n := range run.Nodes {
			if n.ID == run.BestNodeID {
				bestAcc = n.Accuracy
				break
			}
		}
		fmt.Printf("%s%s%s\n", Dim, i18n.T("si.progress",
			"run", safe(run.RunID), "status", safe(run.Status),
			"nodes", strconv.Itoa(len(run.Nodes)),
			"spent", fmt.Sprintf("%.2f", run.Cost.TotalUSD),
			"budget", fmt.Sprintf("%.2f", run.Cost.MaxCostUSD),
			"best", strconv.Itoa(run.BestNodeID),
			"acc", fmt.Sprintf("%.1f%%", bestAcc*100)), Reset)
	})
	if err != nil {
		fmt.Printf("%s✗ %s%s\n", Red, i18n.T("si.failed", "error", safe(err.Error())), Reset)
		return
	}
	fmt.Printf("%s%s%s\n", Green, i18n.T("si.done",
		"run", safe(res.RunID), "status", safe(res.Status),
		"best", strconv.Itoa(res.BestNodeID), "judge_best", strconv.Itoa(res.JudgeBestID),
		"spent", fmt.Sprintf("%.2f", res.Cost.TotalUSD), "budget", fmt.Sprintf("%.2f", res.Cost.MaxCostUSD)), Reset)
}

func siStop(ctx context.Context, args []string, app *App) {
	var runID string
	if len(args) > 0 {
		runID = args[0]
	}
	res, err := app.Workspace.StopSelfImprove(ctx, runID)
	if err != nil {
		fmt.Printf("%s✗ %s%s\n", Red, i18n.T("si.failed", "error", safe(err.Error())), Reset)
		return
	}
	fmt.Println(i18n.T("si.stopped", "run", safe(res.RunID), "status", safe(res.Status)))
}

func siResults(ctx context.Context, args []string, app *App) {
	runs, err := app.Workspace.ListSelfImproveRuns(ctx, 10)
	if err != nil {
		fmt.Printf("%s✗ %s%s\n", Red, i18n.T("si.failed", "error", safe(err.Error())), Reset)
		return
	}
	if len(runs) == 0 {
		fmt.Println(i18n.T("si.no_runs"))
		return
	}
	if len(args) > 0 {
		for _, r := range runs {
			if r.RunID == args[0] {
				runs = []api.SelfImproveRun{r}
				break
			}
		}
	}
	for _, r := range runs {
		fmt.Println(i18n.T("si.run_row",
			"run", safe(r.RunID), "target", safe(r.Target), "mode", safe(r.Mode), "status", safe(r.Status),
			"nodes", strconv.Itoa(len(r.Nodes)), "best", strconv.Itoa(r.BestNodeID),
			"spent", fmt.Sprintf("%.2f", r.Cost.TotalUSD), "budget", fmt.Sprintf("%.2f", r.Cost.MaxCostUSD)))
		for _, n := range r.Nodes {
			fmt.Println(i18n.T("si.node_row",
				"id", strconv.Itoa(n.ID), "parent", strconv.Itoa(n.ParentID),
				"acc", fmt.Sprintf("%.1f%%", n.Accuracy*100),
				"bt", fmt.Sprintf("%.2f", n.BTScore),
				"visits", strconv.Itoa(n.Visits),
				"summary", safe(n.Summary)))
		}
	}
}

func siDiff(ctx context.Context, args []string, app *App) {
	nodeID := -1
	var runID string
	for _, a := range args {
		if n, err := strconv.Atoi(strings.TrimPrefix(a, "#")); err == nil {
			nodeID = n
		} else if runID == "" {
			runID = a
		}
	}
	d, err := app.Workspace.GetSelfImproveDiff(ctx, runID, nodeID)
	if err != nil {
		fmt.Printf("%s✗ %s%s\n", Red, i18n.T("si.failed", "error", safe(err.Error())), Reset)
		return
	}
	fmt.Println(i18n.T("si.diff_header", "run", safe(d.RunID), "node", strconv.Itoa(d.NodeID), "branch", safe(d.Branch), "summary", safe(d.Summary)))
	if strings.TrimSpace(d.Diff) == "" {
		fmt.Println(i18n.T("si.diff_empty", "node", strconv.Itoa(d.NodeID)))
		return
	}
	fmt.Println(safe(d.Diff))
}

func siApply(ctx context.Context, args []string, app *App) {
	nodeID := -1
	var runID string
	for _, a := range args {
		if n, err := strconv.Atoi(strings.TrimPrefix(a, "#")); err == nil {
			nodeID = n
		} else if runID == "" {
			runID = a
		}
	}
	if nodeID < 0 {
		fmt.Printf("%s%s%s\n", Yellow, i18n.T("si.apply_usage"), Reset)
		return
	}
	d, err := app.Workspace.ApplySelfImproveNode(ctx, runID, nodeID)
	if err != nil {
		fmt.Printf("%s✗ %s%s\n", Red, i18n.T("si.failed", "error", safe(err.Error())), Reset)
		return
	}
	fmt.Printf("%s%s%s\n", Green, i18n.T("si.applied", "node", strconv.Itoa(d.NodeID), "files", safe(strings.Join(d.ChangedFiles, ", "))), Reset)
}
