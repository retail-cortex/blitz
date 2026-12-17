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

# The GitHub Action's steps (spec_027_parity PAR-INT-01; STWD-03), from the
# event in GITHUB_EVENT_PATH:
#
#   blitz-action.sh decide        prints run=true|false and why, for GITHUB_OUTPUT
#   blitz-action.sh prompt        prints the prompt for blitz exec
#   blitz-action.sh post <json>   comments the answer, posts steward inline PR
#                                 review comments (MODE=steward), or opens a PR
#   blitz-action.sh post-steward <steward.json>
#                                 posts diff-anchored inline PR review comments
#                                 from `blitz spec steward --format json`
#
# MODE is auto (answer a mention), review (review the pull request), steward
# (run spec-aware PR steward with inline review comments), or issue-to-pr
# (implement the issue on a branch); TRIGGER is the phrase a comment must hold
# (auto mode); PROMPT, when set, replaces the made-up one.

set -euo pipefail

event="${GITHUB_EVENT_PATH:?no GITHUB_EVENT_PATH}"
mode="${MODE:-auto}"
trigger="${TRIGGER:-@blitz}"

j() { jq -r "$1 // empty" "$event"; }

# number is the issue or pull request the event is about.
number() { j '.pull_request.number // .issue.number'; }

is_pr() { [ -n "$(j '.pull_request.number // .issue.pull_request.url')" ]; }

decide() {
  case "$mode" in
    review)
      if is_pr; then echo "run=true"; else echo "run=false"; echo "reason=review needs a pull request event"; fi
      return ;;
    steward)
      if is_pr; then echo "run=true"; else echo "run=false"; echo "reason=steward needs a pull request event"; fi
      return ;;
    issue-to-pr)
      if [ -n "$(j '.issue.number')" ] && ! is_pr; then echo "run=true"; else echo "run=false"; echo "reason=issue-to-pr needs an issue event"; fi
      return ;;
    auto) ;;
    *) echo "run=false"; echo "reason=unknown mode $mode"; return ;;
  esac
  body="$(j '.comment.body // .review.body // .issue.body')"
  case "$body" in
    *"$trigger"*) ;;
    *) echo "run=false"; echo "reason=no $trigger in the text"; return ;;
  esac
  # Only people with write access to the repository can start a run.
  who="$(j '.comment.author_association // .review.author_association // .issue.author_association')"
  case "$who" in
    OWNER | MEMBER | COLLABORATOR) echo "run=true" ;;
    *) echo "run=false"; echo "reason=$who can't start a run: only owners, members and collaborators" ;;
  esac
}

prompt() {
  if [ -n "${PROMPT:-}" ]; then
    printf '%s\n' "$PROMPT"
    return
  fi
  n="$(number)"
  title="$(j '.pull_request.title // .issue.title')"
  body="$(j '.pull_request.body // .issue.body')"
  case "$mode" in
    review)
      base="$(j '.pull_request.base.ref')"
      printf 'Review pull request #%s, "%s", against origin/%s: run git diff origin/%s...HEAD and read what it touches. Report bugs, security problems and missing tests, most serious first, each with its file and line; say plainly if you find nothing. Change nothing.\n\nIts description:\n%s\n' \
        "$n" "$title" "${base:-main}" "${base:-main}" "$body"
      ;;
    issue-to-pr)
      printf 'Resolve issue #%s, "%s". Make the change in this repository, with tests, and check it builds and the tests pass. Don'"'"'t commit or push: that is done for you. Finish with a short summary of what you changed, for the pull request.\n\nThe issue:\n%s\n' "$n" "$title" "$body"
      ;;
    *)
      ask="$(j '.comment.body // .review.body // .issue.body')"
      kind=issue
      is_pr && kind="pull request"
      printf 'On %s #%s, "%s", someone asked you:\n\n%s\n\nAnswer in a comment (GitHub Markdown). Change nothing unless asked to.\n\nThe %s'"'"'s description:\n%s\n' \
        "$kind" "$n" "$title" "$ask" "$kind" "$body"
      ;;
  esac
}

# post_steward consumes `blitz spec steward --format json` output and posts
# diff-anchored inline PR review comments via the GitHub Pull Request Reviews
# API, falling back to a summary comment when findings have no diff line or if
# review submission fails (Implements: STWD-03).
post_steward() {
  report="${1:?post-steward needs the steward JSON file}"
  if [ ! -s "$report" ] || ! jq -e 'type == "object"' "$report" >/dev/null 2>&1; then
    echo "blitz spec steward produced no JSON report; skipping PR review comments" >&2
    return 0
  fi
  n="$(number)"
  repo="${GITHUB_REPOSITORY:-$(j '.repository.full_name')}"
  [ -n "$repo" ] || repo="{owner}/{repo}"
  commit_id="$(j '.pull_request.head.sha')"
  tmp="${RUNNER_TEMP:-/tmp}"

  cost="$(jq -r 'if (.cost_usd // 0) > 0 then "$" + (.cost_usd * 100 | round / 100 | tostring) else "" end' "$report")"
  footer="—
*Blitz Spec Steward${cost:+, $cost}*"

  inline_count="$(jq '[(.findings // [])[] | select(.in_diff == true and ((.path // "") != "") and ((.line // 0) > 0))] | length' "$report")"

  summary_md="$(jq -r --arg footer "$footer" '
    def loc:
      if ((.path // "") != "") and ((.line // 0) > 0) then "`" + .path + ":" + (.line | tostring) + "` "
      elif ((.path // "") != "") then "`" + .path + "` "
      elif ((.spec // "") != "") then "`" + .spec + "` "
      else ""
      end;
    def bullet:
      "- **[" + ((.severity // "info") | ascii_upcase) + "]** "
      + loc
      + "(" + (.code // "finding") + (if ((.requirement_id // "") != "") then ", `" + .requirement_id + "`" else "" end) + "): "
      + (.message // "");
    (if .summary.passed == false then "FAILED" else "PASSED" end) as $summary_status |
    [(.findings // [])[] | select((.in_diff != true) or ((.path // "") == "") or ((.line // 0) <= 0))] as $non_diff |
    [
      "### Spec Steward: " + $summary_status,
      "",
      (.summary.text // ""),
      (if ($non_diff | length) > 0 then
        "\n#### Findings without a diff line\n" + ($non_diff | map(bullet) | join("\n"))
      else empty end),
      (if ((.problem // "") != "") then "\n> Note: " + .problem else empty end),
      "",
      $footer
    ] | join("\n")
  ' "$report")"

  if [ "$inline_count" -gt 0 ]; then
    review_file="$tmp/blitz-steward-review.json"
    jq --arg body "$summary_md" --arg commit_id "$commit_id" '
      {
        event: "COMMENT",
        body: $body,
        comments: [
          (.findings // [])[]
          | select(.in_diff == true and ((.path // "") != "") and ((.line // 0) > 0))
          | {
              path: .path,
              line: .line,
              side: "RIGHT",
              body: (
                "**[" + ((.severity // "info") | ascii_upcase) + "] "
                + (.code // "finding")
                + (if ((.requirement_id // "") != "") then " (`" + .requirement_id + "`)" else "" end)
                + "**\n\n"
                + (.message // "")
              )
            }
        ]
      }
      + (if $commit_id != "" then {commit_id: $commit_id} else {} end)
    ' "$report" > "$review_file"

    if gh api --method POST \
      -H "Accept: application/vnd.github+json" \
      "repos/${repo}/pulls/${n}/reviews" \
      --input "$review_file"; then
      return 0
    fi

    # Fallback if inline PR review submission fails: include every finding in a summary comment.
    jq -r --arg footer "$footer" '
      def loc:
        if ((.path // "") != "") and ((.line // 0) > 0) then "`" + .path + ":" + (.line | tostring) + "` "
        elif ((.path // "") != "") then "`" + .path + "` "
        elif ((.spec // "") != "") then "`" + .spec + "` "
        else ""
        end;
      def bullet:
        "- **[" + ((.severity // "info") | ascii_upcase) + "]** "
        + loc
        + "(" + (.code // "finding") + (if ((.requirement_id // "") != "") then ", `" + .requirement_id + "`" else "" end) + "): "
        + (.message // "");
      [
        "### Spec Steward: " + (if .summary.passed == false then "FAILED" else "PASSED" end),
        "",
        (.summary.text // ""),
        (if ((.findings // []) | length) > 0 then
          "\n#### Findings\n" + ((.findings // []) | map(bullet) | join("\n"))
        else empty end),
        (if ((.problem // "") != "") then "\n> Note: " + .problem else empty end),
        "",
        $footer
      ] | join("\n")
    ' "$report" > "$tmp/blitz-comment.md"
    gh issue comment "$n" --body-file "$tmp/blitz-comment.md"
    return 0
  fi

  printf '%s\n' "$summary_md" > "$tmp/blitz-comment.md"
  gh issue comment "$n" --body-file "$tmp/blitz-comment.md"
}

post() {
  result="${1:?post needs the result file}"
  if [ "$mode" = steward ]; then
    post_steward "$result"
    return
  fi
  n="$(number)"
  answer="$(jq -r '.result // ""' "$result")"
  failed="$(jq -r '.is_error // false' "$result")"
  cost="$(jq -r 'if .cost_usd then "$" + (.cost_usd * 100 | round / 100 | tostring) else "" end' "$result")"
  footer="—
*Blitz${cost:+, $cost}*"
  if [ "$failed" = true ]; then
    answer="Blitz couldn't finish: $(jq -r '.error // "unknown error"' "$result")

$answer"
  fi
  if [ "$mode" = issue-to-pr ] && [ "$failed" != true ] && [ -n "$(git status --porcelain)" ]; then
    branch="blitz/issue-$n"
    git checkout -b "$branch"
    git add -A
    git -c user.name="blitz[bot]" -c user.email="blitz-bot@users.noreply.github.com" commit -q -m "Resolve #$n" -m "$answer"
    git push -q origin "$branch"
    gh pr create --head "$branch" --title "$(j '.issue.title')" --body "$answer

Resolves #$n.
$footer"
    return
  fi
  printf '%s\n\n%s\n' "$answer" "$footer" > "${RUNNER_TEMP:-/tmp}/blitz-comment.md"
  gh issue comment "$n" --body-file "${RUNNER_TEMP:-/tmp}/blitz-comment.md"
}

case "${1:-}" in
  decide) decide ;;
  prompt) prompt ;;
  post) post "${2:-}" ;;
  post-steward) post_steward "${2:-}" ;;
  *) echo "usage: blitz-action.sh decide|prompt|post|post-steward <result.json>" >&2; exit 2 ;;
esac
