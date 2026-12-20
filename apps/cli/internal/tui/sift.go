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

var siSubcommands = map[string]func(context.Context, []string, *App){
	"recommend": siRecommend,
	"run":       siRun,
	"stop":      siStop,
	"results":   siResults,
	"diff":      siDiff,
	"apply":     siApply,
}

// cmdSI handles /si for SIFT recursive self-improvement configuration,
// cost/model recommendations, execution, diff review, and human-gated apply
// (.agents/specs/016 SIFT-12..SIFT-16).
func cmdSI(ctx context.Context, args []string, app *App) {
	if len(args) > 0 {
		if fn, ok := siSubcommands[strings.ToLower(args[0])]; ok {
			fn(ctx, args[1:], app)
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

func parseIntRange(val string, minVal, maxVal int, dst *int) bool {
	n, err := strconv.Atoi(val)
	if err != nil || n < minVal || (maxVal > 0 && n > maxVal) {
		return false
	}
	*dst = n
	return true
}

func parseSINumericFlag(flag, val string, s *api.SelfImproveSettings) bool {
	switch flag {
	case "budget":
		v, err := strconv.ParseFloat(val, 64)
		if err != nil || v <= 0 {
			return false
		}
		s.MaxCostUSD = v
		return true
	case "nodes":
		return parseIntRange(val, 1, 0, &s.MaxNodes)
	case "targets":
		return parseIntRange(val, 0, 10, &s.MaxComparisons)
	default: // "trials"
		return parseIntRange(val, 1, 0, &s.ConsistencyTrials)
	}
}

func clearSIModelValue(v string) string {
	switch strings.ToLower(v) {
	case "auto", "default", "clear":
		return ""
	default:
		return v
	}
}

func parseSIModelFlag(flag, val string, allowClear bool, s *api.SelfImproveSettings) {
	if allowClear {
		val = clearSIModelValue(val)
	}
	switch flag {
	case "coding":
		s.CodingModel = val
	case "expand":
		s.ExpandModel = val
	case "judge":
		s.JudgeModel = val
	case "frontier-judge":
		s.FrontierJudgeModel = val
	}
}

// parseSISharedFlag parses numeric and model flags shared by /si settings and /si run.
func parseSISharedFlag(args []string, i int, allowClear bool, s *api.SelfImproveSettings) (matched, ok bool) {
	flag := strings.ToLower(args[i])
	switch flag {
	case "budget", "nodes", "targets", "trials":
		if i+1 >= len(args) {
			return true, false
		}
		return true, parseSINumericFlag(flag, args[i+1], s)
	case "coding", "expand", "judge", "frontier-judge":
		if i+1 >= len(args) {
			return true, false
		}
		parseSIModelFlag(flag, args[i+1], allowClear, s)
		return true, true
	default:
		return false, false
	}
}

func parseOnOff(args []string, i int, dst *bool) (int, bool) {
	if i+1 >= len(args) || (args[i+1] != "on" && args[i+1] != "off") {
		return i, false
	}
	*dst = args[i+1] == "on"
	return i + 1, true
}

func parseSISettingsOnlyFlag(args []string, i int, s *api.SelfImproveSettings) (int, bool) {
	switch strings.ToLower(args[i]) {
	case "status":
		return i, true
	case "on":
		s.Enabled = true
		return i, true
	case "off":
		s.Enabled = false
		return i, true
	case "nudge":
		return parseOnOff(args, i, &s.Nudge)
	case "skills":
		return parseOnOff(args, i, &s.UseSkillRubrics)
	case "timeout":
		if i+1 >= len(args) {
			return i, false
		}
		if d, err := time.ParseDuration(args[i+1]); err != nil || d <= 0 {
			return i, false
		}
		s.MaxWallTime = args[i+1]
		return i + 1, true
	default:
		return i, false
	}
}

func parseSISettings(args []string, cur api.SelfImproveSettings) (api.SelfImproveSettings, bool, bool) {
	next := cur
	for i := 0; i < len(args); i++ {
		if matched, ok := parseSISharedFlag(args, i, true, &next); matched {
			if !ok {
				return cur, false, false
			}
			i++
			continue
		}
		nextI, ok := parseSISettingsOnlyFlag(args, i, &next)
		if !ok {
			return cur, false, false
		}
		i = nextI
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

func applySIRunOption(flag, val string, req *api.SelfImproveStartRequest) {
	switch flag {
	case "allow":
		for _, p := range strings.Split(val, ",") {
			if p = strings.TrimSpace(p); p != "" {
				req.AllowPaths = append(req.AllowPaths, p)
			}
		}
	case "easy", "easy_cmd":
		req.EasyCmd = val
	case "eval", "eval_cmd":
		req.EvalCmd = val
		if req.Mode == "" {
			req.Mode = "code"
		}
	case "mode":
		req.Mode = strings.ToLower(val)
	}
}

func parseSIRunOnlyArg(args []string, i int, req *api.SelfImproveStartRequest) (int, bool) {
	flag := strings.ToLower(args[i])
	switch flag {
	case "allow", "easy", "easy_cmd", "eval", "eval_cmd", "mode":
		if i+1 >= len(args) {
			return i, false
		}
		applySIRunOption(flag, args[i+1], req)
		return i + 1, true
	case "include-scripts":
		req.IncludeSkillScripts = true
		return i, true
	default:
		if req.Target != "" {
			return i, false
		}
		req.Target = args[i]
		return i, true
	}
}

// tokenizeSIArgs performs shell-style quote-aware tokenization so quoted
// multi-word command flag values (eval "..." and easy "...") parse cleanly
// without usage errors (Implements: SIFTA-05).
func tokenizeSIArgs(input string) ([]string, bool) {
	var (
		tokens  []string
		cur     strings.Builder
		inToken bool
		quote   byte // 0, '\'', or '"'
	)
	flush := func() {
		if inToken {
			tokens = append(tokens, cur.String())
			cur.Reset()
			inToken = false
		}
	}
	for i := 0; i < len(input); i++ {
		ch := input[i]
		switch {
		case quote == '\'':
			if ch == '\'' {
				quote = 0
			} else {
				cur.WriteByte(ch)
			}
		case quote == '"':
			if ch == '"' {
				quote = 0
			} else if ch == '\\' && i+1 < len(input) {
				next := input[i+1]
				if next == '"' || next == '\\' {
					cur.WriteByte(next)
					i++
				} else {
					cur.WriteByte(ch)
				}
			} else {
				cur.WriteByte(ch)
			}
		default:
			switch ch {
			case ' ', '\t', '\n', '\r':
				flush()
			case '\'', '"':
				quote = ch
				inToken = true
			case '\\':
				if i+1 >= len(input) {
					return nil, false
				}
				i++
				cur.WriteByte(input[i])
				inToken = true
			default:
				cur.WriteByte(ch)
				inToken = true
			}
		}
	}
	if quote != 0 {
		return nil, false
	}
	flush()
	return tokens, true
}

// rejoinQuotedTokens normalizes whitespace-split argument slices that still
// carry raw shell quotes (Implements: SIFTA-05). Already-tokenized slices
// without leading quotes pass through unchanged.
func rejoinQuotedTokens(args []string) ([]string, bool) {
	hasRawQuotes := false
	for _, a := range args {
		if len(a) > 0 && (a[0] == '"' || a[0] == '\'') {
			hasRawQuotes = true
			break
		}
	}
	if !hasRawQuotes {
		return args, true
	}
	var out []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if len(tok) == 0 || (tok[0] != '"' && tok[0] != '\'') {
			out = append(out, tok)
			continue
		}
		joined := tok
		for {
			parsed, ok := tokenizeSIArgs(joined)
			if ok && len(parsed) == 1 {
				out = append(out, parsed[0])
				break
			}
			i++
			if i >= len(args) {
				return nil, false
			}
			joined += " " + args[i]
		}
	}
	return out, true
}

// parseSIRunLine tokenizes a raw `/si run ...` argument string with shell-style
// quote awareness before parsing run options (Implements: SIFTA-05).
func parseSIRunLine(line string) (api.SelfImproveStartRequest, bool) {
	tokens, ok := tokenizeSIArgs(line)
	if !ok {
		return api.SelfImproveStartRequest{}, false
	}
	return parseSIRunArgs(tokens)
}

func parseSIRunArgs(args []string) (api.SelfImproveStartRequest, bool) {
	args, ok := rejoinQuotedTokens(args)
	if !ok {
		return api.SelfImproveStartRequest{}, false
	}
	req := api.SelfImproveStartRequest{}
	for i := 0; i < len(args); i++ {
		if matched, ok := parseSISharedFlag(args, i, false, &req.Settings); matched {
			if !ok {
				return req, false
			}
			i++
			continue
		}
		nextI, ok := parseSIRunOnlyArg(args, i, &req)
		if !ok {
			return req, false
		}
		i = nextI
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
		SessionID:           sessionID,
		Target:              req.Target,
		Mode:                req.Mode,
		IncludeSkillScripts: req.IncludeSkillScripts,
		Overrides:           req.Settings,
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
		SessionID:           req.SessionID,
		Target:              req.Target,
		Mode:                req.Mode,
		IncludeSkillScripts: req.IncludeSkillScripts,
		Overrides:           req.Settings,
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

func filterSIRuns(runs []api.SelfImproveRun, runID string) []api.SelfImproveRun {
	for _, r := range runs {
		if r.RunID == runID {
			return []api.SelfImproveRun{r}
		}
	}
	return nil
}

func siResults(ctx context.Context, args []string, app *App) {
	runs, err := app.Workspace.ListSelfImproveRuns(ctx, 10)
	if err != nil {
		fmt.Printf("%s✗ %s%s\n", Red, i18n.T("si.failed", "error", safe(err.Error())), Reset)
		return
	}
	if len(args) > 0 {
		runs = filterSIRuns(runs, args[0])
	}
	if len(runs) == 0 {
		fmt.Println(i18n.T("si.no_runs"))
		return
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

func parseSINodeArgs(args []string) (runID string, nodeID int) {
	nodeID = -1
	for _, a := range args {
		if n, err := strconv.Atoi(strings.TrimPrefix(a, "#")); err == nil {
			nodeID = n
		} else if runID == "" {
			runID = a
		}
	}
	return runID, nodeID
}

func siDiff(ctx context.Context, args []string, app *App) {
	runID, nodeID := parseSINodeArgs(args)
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
	runID, nodeID := parseSINodeArgs(args)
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
