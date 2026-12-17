#!/usr/bin/env bash
# Copyright 2026 Retail Cortex
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# blitz-action.sh against sample events, with a fake gh.

set -euo pipefail

script="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"
cat > "$work/bin/gh" <<'GH'
#!/bin/sh
echo "gh $*" >> "$GH_LOG"
prev=""
for a in "$@"; do
  case "$prev" in
    --body-file|--input) cat "$a" >> "$GH_LOG"; echo "" >> "$GH_LOG" ;;
  esac
  prev="$a"
done
if [ "${GH_FAIL_API:-0}" = "1" ] && [ "$1" = "api" ]; then
  exit 1
fi
GH
chmod +x "$work/bin/gh"
export PATH="$work/bin:$PATH" GH_LOG="$work/gh.log" RUNNER_TEMP="$work"
fail() { echo "FAIL: $*"; exit 1; }

event() { printf '%s' "$1" > "$work/event.json"; export GITHUB_EVENT_PATH="$work/event.json"; }
expect() { # mode, want (run=…), event
  event "$3"
  # sed reads to the end: head would exit after a line, and decide's next
  # write would then die of SIGPIPE, failing the test under pipefail.
  got="$(MODE="$1" bash "$script" decide | sed -n 1p)"
  [ "$got" = "$2" ] || fail "$1 on $3: $got, want $2"
}

mention='{"issue": {"number": 7, "title": "Crash on start", "body": "It crashes."}, "comment": {"body": "@blitz why?", "author_association": "MEMBER"}}'
expect auto run=true "$mention"
expect auto run=false '{"issue": {"number": 7}, "comment": {"body": "@blitz why?", "author_association": "NONE"}}'
expect auto run=false '{"issue": {"number": 7}, "comment": {"body": "thanks", "author_association": "OWNER"}}'
pr='{"repository": {"full_name": "retail-cortex/blitz"}, "pull_request": {"number": 9, "title": "Add cache", "body": "Adds a cache.", "base": {"ref": "main"}, "head": {"sha": "abc123def"}}}'
expect review run=true "$pr"
expect review run=false "$mention"
expect steward run=true "$pr"
expect steward run=false "$mention"
issue='{"issue": {"number": 12, "title": "Add --json", "body": "Please add --json."}}'
expect issue-to-pr run=true "$issue"
expect issue-to-pr run=false "$pr"
expect nonsense run=false "$pr"
TRIGGER=/ask expect auto run=true '{"issue": {"number": 1}, "comment": {"body": "/ask hi", "author_association": "OWNER"}}'

event "$mention"
p="$(MODE=auto bash "$script" prompt)"
case "$p" in *"On issue #7, \"Crash on start\", someone asked you:"*"@blitz why?"*"It crashes."*) ;; *) fail "auto prompt: $p" ;; esac
event "$pr"
p="$(MODE=review bash "$script" prompt)"
case "$p" in *"Review pull request #9"*"git diff origin/main...HEAD"*) ;; *) fail "review prompt: $p" ;; esac
p="$(MODE=review PROMPT="just this" bash "$script" prompt)"
[ "$p" = "just this" ] || fail "PROMPT: $p"

# A comment with the answer and the cost.
event "$mention"
echo '{"result": "Because X.", "is_error": false, "cost_usd": 0.1234}' > "$work/result.json"
MODE=auto bash "$script" post "$work/result.json"
grep -q "gh issue comment 7 --body-file" "$GH_LOG" || fail "no comment: $(cat "$GH_LOG")"
grep -q "Because X." "$GH_LOG" || fail "no answer in the comment"
grep -q 'Blitz, \$0.12' "$GH_LOG" || fail "no cost: $(cat "$GH_LOG")"
echo '{"result": "", "is_error": true, "error": "cost limit"}' > "$work/result.json"
MODE=auto bash "$script" post "$work/result.json"
grep -q "Blitz couldn't finish: cost limit" "$GH_LOG" || fail "no failure note"

# issue-to-pr: the changes go on a branch, pushed, with a pull request.
git init -q --bare "$work/remote.git"
git init -q "$work/repo"
cd "$work/repo"
git -c user.name=t -c user.email=t@example.com commit -q --allow-empty -m first
git remote add origin "$work/remote.git"
echo change > file.txt
event "$issue"
echo '{"result": "Added --json.", "is_error": false}' > "$work/result.json"
: > "$GH_LOG"
MODE=issue-to-pr bash "$script" post "$work/result.json"
git --git-dir="$work/remote.git" rev-parse --verify -q refs/heads/blitz/issue-12 >/dev/null || fail "branch not pushed"
grep -q "gh pr create --head blitz/issue-12 --title Add --json" "$GH_LOG" || fail "no pull request: $(cat "$GH_LOG")"
grep -q "Resolves #12." "$GH_LOG" || fail "no Resolves line"

# Proves STWD-03: steward mode posts diff-anchored inline PR review comments
# via GitHub Pull Request Reviews API, with non-diff findings in the review body.
event "$pr"
cat > "$work/steward-mixed.json" <<'JSON'
{
  "base": "origin/main",
  "changed_files": ["pkg/foo.go", ".agents/specs/011-spec-pr-steward.md"],
  "findings": [
    {
      "source": "verify",
      "severity": "error",
      "code": "missing-traceability",
      "spec": "011-spec-pr-steward.md",
      "requirement_id": "STWD-01",
      "path": ".agents/specs/011-spec-pr-steward.md",
      "line": 18,
      "in_diff": true,
      "message": "Requirement STWD-01 has no code traceability."
    },
    {
      "source": "impact",
      "severity": "warning",
      "code": "impact-place",
      "spec": "011-spec-pr-steward.md",
      "requirement_id": "STWD-02",
      "path": "pkg/other.go",
      "line": 44,
      "in_diff": false,
      "message": "Impacted file outside diff."
    }
  ],
  "drift": [],
  "summary": {
    "specs_checked": 1,
    "changed_files": 2,
    "findings": 2,
    "errors": 1,
    "warnings": 1,
    "untraced_count": 1,
    "passed": false,
    "text": "Spec steward failed (1 untraced): 1 spec(s) checked, 2 changed file(s), 2 finding(s)."
  },
  "cost_usd": 0.041
}
JSON
: > "$GH_LOG"
MODE=steward bash "$script" post "$work/steward-mixed.json"
grep -q "gh api --method POST -H Accept: application/vnd.github+json repos/retail-cortex/blitz/pulls/9/reviews --input" "$GH_LOG" || fail "no PR review API call: $(cat "$GH_LOG")"
grep -q '"commit_id": "abc123def"' "$GH_LOG" || fail "missing commit_id in review payload: $(cat "$GH_LOG")"
grep -q '"path": ".agents/specs/011-spec-pr-steward.md"' "$GH_LOG" || fail "missing inline diff path: $(cat "$GH_LOG")"
grep -q '"line": 18' "$GH_LOG" || fail "missing inline diff line: $(cat "$GH_LOG")"
grep -q '"side": "RIGHT"' "$GH_LOG" || fail "missing RIGHT side: $(cat "$GH_LOG")"
grep -q 'Findings without a diff line' "$GH_LOG" || fail "missing non-diff summary section: $(cat "$GH_LOG")"
grep -q 'Impacted file outside diff.' "$GH_LOG" || fail "missing non-diff finding: $(cat "$GH_LOG")"
grep -q 'Spec Steward: FAILED' "$GH_LOG" || fail "missing FAILED status: $(cat "$GH_LOG")"
grep -q 'Blitz Spec Steward, \$0.04' "$GH_LOG" || fail "missing steward cost: $(cat "$GH_LOG")"

# Proves STWD-03 fallback: when no finding has a diff line, posts a summary comment.
cat > "$work/steward-nodiff.json" <<'JSON'
{
  "base": "origin/main",
  "findings": [
    {
      "source": "verify",
      "severity": "error",
      "code": "spec-drift",
      "spec": "001-overview.md",
      "requirement_id": "OV-01",
      "path": ".agents/specs/001-overview.md",
      "line": 5,
      "in_diff": false,
      "message": "Approved requirement OV-01 drifted."
    }
  ],
  "drift": [{"spec": "001-overview.md", "id": "OV-01", "why": "changed"}],
  "summary": {
    "specs_checked": 1,
    "findings": 1,
    "errors": 1,
    "drift_count": 1,
    "passed": false,
    "text": "Spec steward failed (1 drift): 1 spec(s) checked."
  }
}
JSON
: > "$GH_LOG"
bash "$script" post-steward "$work/steward-nodiff.json"
grep -q "gh issue comment 9 --body-file" "$GH_LOG" || fail "expected fallback summary comment: $(cat "$GH_LOG")"
grep -q "Approved requirement OV-01 drifted." "$GH_LOG" || fail "missing non-diff finding in fallback comment: $(cat "$GH_LOG")"
if grep -q "pulls/9/reviews" "$GH_LOG"; then fail "should not call PR review API without diff lines: $(cat "$GH_LOG")"; fi

# Proves STWD-03 resilience: if PR review API fails, falls back to summary comment with all findings.
: > "$GH_LOG"
GH_FAIL_API=1 MODE=steward bash "$script" post "$work/steward-mixed.json"
grep -q "gh issue comment 9 --body-file" "$GH_LOG" || fail "expected fallback comment on API failure: $(cat "$GH_LOG")"
grep -q "Requirement STWD-01 has no code traceability." "$GH_LOG" || fail "inline finding dropped on API fallback: $(cat "$GH_LOG")"
grep -q "Impacted file outside diff." "$GH_LOG" || fail "non-diff finding dropped on API fallback: $(cat "$GH_LOG")"

# Proves STWD-03 resilience: empty or non-JSON steward output skips posting without crashing.
: > "$GH_LOG"
: > "$work/steward-empty.json"
MODE=steward bash "$script" post "$work/steward-empty.json" 2>/dev/null
[ ! -s "$GH_LOG" ] || fail "should not call gh on empty steward report: $(cat "$GH_LOG")"

echo PASS
