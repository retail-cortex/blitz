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

package sift

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var ratioPattern = regexp.MustCompile(`(?i)(?:passed\s*[:=]\s*|score\s*[:=]\s*)?(\d+)\s*/\s*(\d+)`)
var floatScorePattern = regexp.MustCompile(`(?i)\bscore\s*[:=]\s*([0-9]+(?:\.[0-9]+)?)(%?)`)

// ParseBenchmarkScore parses a Code-Benchmark evaluation command's stdout and
// exit code into a normalized score in [0, 1] and a concise summary
// (Implements: SIFT-05).
//
// format may be "auto", "json", "ratio", or "exit".
func ParseBenchmarkScore(format, stdout string, exitCode int) (float64, string, error) {
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = "auto"
	}
	switch format {
	case "exit":
		if exitCode == 0 {
			return 1.0, "exit 0", nil
		}
		return 0.0, fmt.Sprintf("exit %d", exitCode), nil
	case "json":
		sc, sum, ok := parseJSONScore(stdout)
		if !ok {
			return 0, "", fmt.Errorf("sift: expected JSON {\"score\": ...} or {\"passed\": N, \"total\": M} in benchmark output")
		}
		return sc, sum, nil
	case "ratio":
		sc, sum, ok := parseRatioScore(stdout)
		if !ok {
			return 0, "", fmt.Errorf("sift: expected N/M pass ratio in benchmark output")
		}
		return sc, sum, nil
	case "auto":
		if sc, sum, ok := parseJSONScore(stdout); ok {
			return sc, sum, nil
		}
		if sc, sum, ok := parseRatioScore(stdout); ok {
			return sc, sum, nil
		}
		if exitCode == 0 {
			return 1.0, "exit 0", nil
		}
		return 0.0, fmt.Sprintf("exit %d", exitCode), nil
	default:
		return 0, "", fmt.Errorf("sift: unknown score_format %q", format)
	}
}

func parseJSONScore(stdout string) (float64, string, bool) {
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") || !strings.HasSuffix(line, "}") {
			continue
		}
		var doc struct {
			Score  *float64 `json:"score"`
			Passed *int     `json:"passed"`
			Total  *int     `json:"total"`
		}
		if err := json.Unmarshal([]byte(line), &doc); err != nil {
			continue
		}
		if doc.Score != nil {
			sc := *doc.Score
			if sc > 1 && sc <= 100 {
				sc /= 100
			}
			sc = clampUnit(sc)
			return sc, fmt.Sprintf("score=%.3f", sc), true
		}
		if doc.Passed != nil && doc.Total != nil && *doc.Total > 0 {
			sc := clampUnit(float64(*doc.Passed) / float64(*doc.Total))
			return sc, fmt.Sprintf("%d/%d (%.1f%%)", *doc.Passed, *doc.Total, sc*100), true
		}
	}
	return 0, "", false
}

func parseRatioScore(stdout string) (float64, string, bool) {
	if m := floatScorePattern.FindStringSubmatch(stdout); len(m) == 3 {
		v, err := strconv.ParseFloat(m[1], 64)
		if err == nil {
			if m[2] == "%" || (v > 1 && v <= 100) {
				v /= 100
			}
			v = clampUnit(v)
			return v, fmt.Sprintf("score=%.3f", v), true
		}
	}
	matches := ratioPattern.FindAllStringSubmatch(stdout, -1)
	for i := len(matches) - 1; i >= 0; i-- {
		passed, err1 := strconv.Atoi(matches[i][1])
		total, err2 := strconv.Atoi(matches[i][2])
		if err1 == nil && err2 == nil && total > 0 && passed <= total {
			sc := clampUnit(float64(passed) / float64(total))
			return sc, fmt.Sprintf("%d/%d (%.1f%%)", passed, total, sc*100), true
		}
	}
	return 0, "", false
}

func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
