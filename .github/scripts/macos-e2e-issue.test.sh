#!/usr/bin/env bash
# CI's changes job runs this table against a fake Actions and Issues API.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
script=${1:-$here/macos-e2e-issue.sh}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
failure_title="macOS: nightly VS Code CLI-discovery e2e"
coverage_title="macOS: nightly VS Code CLI-discovery E2E did not run"
test_step="Run macOS CLI-discovery E2E"

cat >"$tmp/gh" <<'EOS'
#!/usr/bin/env bash
set -euo pipefail
case "$1:$2" in
  api:*runs/300/jobs\?*) cat "$FIXTURE/current";;
  api:*runs/201/jobs\?*) cat "$FIXTURE/last";;
  api:*runs/100/jobs\?*) cat "$FIXTURE/older";;
  api:*runs/300) echo "2026-12-11";;
  api:*workflows/macos-e2e-nightly.yml/runs\?*) cat "$FIXTURE/history";;
  issue:list)
    if [[ "$*" == *"E2E did not run"* ]]; then
      printf '%s\n' "${OPEN_COVERAGE:-}"
    else
      printf '%s\n' "${OPEN_FAILURE:-}"
    fi
    exit 0;;
  issue:create|issue:comment|issue:close)
    printf '%s\n' "$*" >>"$FIXTURE/calls"
    while [ "$#" -gt 0 ]; do
      if [ "$1" = --body-file ]; then cat "$2" >>"$FIXTURE/calls"; break; fi
      shift
    done;;
  *) echo "Unexpected gh command: $*" >&2; exit 2;;
esac
EOS
chmod +x "$tmp/gh"

job() {
  jq -cn --arg result "$1" --arg name "${2:-}" --arg step_result "${3:-$1}" \
    --arg step_started "${4:-2026-12-11T06:24:00Z}" '
    {jobs: [{name: "VS Code extension — CLI discovery e2e (macos-latest)",
      conclusion: $result, steps: (if $name == "" then [] else [{
        name: $name, conclusion: $step_result, started_at: $step_started
      }] end)}]}'
}

fixture() {
  dir="$tmp/$1"
  mkdir "$dir"
  job cancelled >"$dir/current"
  job cancelled >"$dir/last"
  job cancelled >"$dir/older"
  # The latest run per date is counted once. Ignore duplicate and current-day attempts.
  cat >"$dir/history" <<'JSON'
{"workflow_runs":[
  {"id":300,"created_at":"2026-12-11T06:23:00Z"},
  {"id":201,"created_at":"2026-12-10T06:24:00Z"},
  {"id":200,"created_at":"2026-12-10T06:23:00Z"},
  {"id":100,"created_at":"2026-12-09T06:23:00Z"}
]}
JSON
}

run() {
  FIXTURE="$dir" GH="$tmp/gh" GITHUB_REPOSITORY=o/r GITHUB_RUN_ID=300 \
    RUN_URL=https://example.invalid/run/300 GITHUB_SHA=0123456789abcdef \
    GITHUB_EVENT_NAME="${1:-schedule}" bash "$script" >"$dir/out" 2>&1 ||
    { cat "$dir/out" >&2; return 1; }
}

has() {
  if ! grep -Fq -- "$1" "$dir/calls" 2>/dev/null; then
    echo "FAIL ${dir##*/}: expected $1" >&2
    return 1
  fi
}

lacks() {
  if grep -Fq -- "$1" "$dir/calls"; then
    echo "FAIL ${dir##*/}: unexpected $1" >&2
    return 1
  fi
}

fixture failed-step
job failure "$test_step" >"$dir/current"
run
has "issue create --repo o/r --title $failure_title"
has "$(printf 'Affected step: `%s`' "$test_step")"

fixture failed-setup
job failure "Build the diagram exporter" >"$dir/current"
# A manual setup failure still reports the exact step without counting a night.
OPEN_FAILURE=7 run workflow_dispatch
has "issue comment 7"
has "$(printf 'Affected step: `%s`' "Build the diagram exporter")"
lacks "$coverage_title"

fixture cancelled-after-start
job cancelled "$test_step" >"$dir/current"
run
has "$(printf 'Affected step: `%s`' "$test_step")"

fixture three-nights
run
has "issue create --repo o/r --title $coverage_title"
has "ending 2026-12-11"
lacks "$failure_title"

fixture already-open
OPEN_COVERAGE=8 run
test ! -s "$dir/calls"

fixture past-start
job failure "$test_step" >"$dir/last"
run
test ! -s "$dir/calls"

fixture two-nights
jq '.workflow_runs |= map(select(.id != 100))' "$dir/history" >"$dir/fewer"
mv "$dir/fewer" "$dir/history"
run
test ! -s "$dir/calls"

fixture manual-cancel
run workflow_dispatch
test ! -s "$dir/calls"

fixture green
job success "$test_step" >"$dir/current"
OPEN_FAILURE=7 OPEN_COVERAGE=8 run
has "issue close 7"
has "issue close 8"

fixture started-but-failed
job failure "$test_step" >"$dir/current"
OPEN_FAILURE=7 OPEN_COVERAGE=8 run
has "issue comment 7"
has "issue close 8"
lacks "issue close 7"

echo "macos-e2e-issue: all cases pass"
