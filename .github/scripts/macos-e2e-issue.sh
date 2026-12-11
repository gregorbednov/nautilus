#!/usr/bin/env bash
# Keep one issue for failures and another for missing nightly E2E coverage.
# Read job steps from Actions so cancellations before the test starts do
# not get reported as test failures. Reruns of a workflow share its UTC date.
set -euo pipefail

gh=${GH:-gh}
repo=${GITHUB_REPOSITORY:?}
run=${RUN_URL:?}
run_id=${GITHUB_RUN_ID:?}
sha=${GITHUB_SHA:-unknown}
event=${GITHUB_EVENT_NAME:-workflow_dispatch}
api="repos/$repo/actions"
job_name="VS Code extension — CLI discovery e2e (macos-latest)"
test_step="Run macOS CLI-discovery E2E"
# Keep using the title recognized by the previous rolling issue script.
failure_title="macOS: nightly VS Code CLI-discovery e2e"
coverage_title="macOS: nightly VS Code CLI-discovery E2E did not run"

job_info() {
  "$gh" api "$api/runs/$1/jobs?filter=latest&per_page=100" |
    jq -c --arg job "$job_name" --arg step "$test_step" '
      ([.jobs[] | select(.name == $job)][0] // {}) |
      {
        conclusion,
        started: any(.steps[]?; .name == $step and .started_at != null
          and .conclusion != "skipped"),
        failedStep: ([.steps[]? | select(.conclusion == "failure") | .name][0] // null),
        interruptedStep: ([.steps[]? | select(.conclusion == "cancelled" and .started_at != null)
          | .name][0] // null)
      }'
}

open_issue() {
  "$gh" issue list --repo "$repo" --state open --search "\"$1\" in:title" \
    --json number,title --jq "[.[] | select(.title==\"$1\")][0].number // empty"
}

body=$(mktemp)
trap 'rm -f "$body"' EXIT
report() {
  local title=$1 num
  num=$(open_issue "$title")
  if [ -n "$num" ]; then
    "$gh" issue comment "$num" --repo "$repo" --body-file "$body"
  else
    "$gh" issue create --repo "$repo" --title "$title" --body-file "$body"
  fi
}

close_issue() {
  local title=$1 comment=$2 num
  num=$(open_issue "$title")
  if [ -n "$num" ]; then
    "$gh" issue close "$num" --repo "$repo" --comment "$comment"
  fi
}

info=$(job_info "$run_id")
conclusion=$(jq -r '.conclusion // "missing"' <<<"$info")
started=$(jq -r '.started' <<<"$info")
if [ "$conclusion" = missing ]; then
  echo "No macOS E2E job found for run $run_id" >&2
  exit 1
fi

if [ "$conclusion" = failure ] || [ "$conclusion" = timed_out ] ||
   { [ "$conclusion" = cancelled ] && [ "$started" = true ]; }; then
  step=$(jq -r '.failedStep // .interruptedStep // "Unavailable in the job record"' <<<"$info")
  {
    printf 'macOS CLI-discovery on main at **%s** ended with **%s**.\n\n' "${sha::8}" "$conclusion"
    printf 'Affected step: `%s`\n\n' "$step"
    printf 'Workflow run: %s\n' "$run"
  } >"$body"
  report "$failure_title"
elif [ "$conclusion" = success ]; then
  close_issue "$failure_title" "Green again: $run"
fi

if [ "$started" = true ]; then
  close_issue "$coverage_title" "The macOS CLI-discovery E2E started again: $run"
  exit 0
fi
[ "$event" = schedule ] || exit 0

day=$("$gh" api "$api/runs/$run_id" --jq '.created_at[:10]')
history=$("$gh" api "$api/workflows/macos-e2e-nightly.yml/runs?branch=main&event=schedule&status=completed&per_page=20")
for offset in 1 2; do
  prior_day=$(date -u -d "$day $offset days ago" +%F)
  peer=$(jq -r --arg day "$prior_day" '
    [.workflow_runs[] | select(.created_at[:10] == $day)] | max_by(.id) | .id // empty
  ' <<<"$history")
  [ -n "$peer" ] || exit 0
  info=$(job_info "$peer")
  [ "$(jq -r '.started' <<<"$info")" = false ] || exit 0
done

# Leave the same coverage issue open during the streak without daily comments.
coverage_issue=$(open_issue "$coverage_title")
if [ -z "$coverage_issue" ]; then
  {
    echo "The macOS CLI-discovery E2E did not start on three consecutive scheduled nights (UTC), ending $day."
    echo
    printf 'Most recent workflow run: %s\n' "$run"
  } >"$body"
  "$gh" issue create --repo "$repo" --title "$coverage_title" --body-file "$body"
fi
