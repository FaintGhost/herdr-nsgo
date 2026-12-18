#!/usr/bin/env bash
# Runs the end-to-end suite: the app, through its own UI, against a real hc core, the real
# Claude Code and Codex, and stand-in models on loopback. docs/e2e.md says what it covers.
#
#   scripts/e2e.sh                 every scenario that must pass
#   scripts/e2e.sh known           only the known-issue scenarios: a report of which still show
#   scripts/e2e.sh -run 'TestE2ECodex'   extra arguments go to go test
#
# It uses a home directory of its own (~/.herdr-e2e, or HERDR_TEST_E2E_HOME) and never touches
# your own core, your agents' settings or their sessions. It installs nothing: hc, claude and
# codex must be on PATH. No account and no network are needed; the models are stand-ins.
set -uo pipefail
cd "$(dirname "$0")/.."

mode=required
if [[ "${1:-}" == "known" ]]; then
  mode=known
  shift
fi
for binary in go hc claude codex; do
  if ! command -v "$binary" >/dev/null; then
    printf 'e2e: %s is not on PATH\n' "$binary" >&2
    exit 2
  fi
done
printf 'hc      %s\n' "$(hc --version 2>&1 | head -n 1)"
printf 'claude  %s\n' "$(claude --version 2>&1 | head -n 1)"
printf 'codex   %s\n' "$(codex --version 2>&1 | tail -n 1)"

export HERDR_TEST_E2E=1 HERDR_TEST_E2E_STRICT=1
export HERDR_TEST_E2E_HOME="${HERDR_TEST_E2E_HOME:-$HOME/.herdr-e2e}"
mkdir -p "$HERDR_TEST_E2E_HOME"
skip=()
if [[ "$mode" == "known" ]]; then
  export HERDR_TEST_E2E_KNOWN=only
  skip=(-skip '^TestE2ERealCore')
fi
# The whole run lives in the suite's home, so that every test in it, the older TestE2ERealCore
# ones included, reaches the suite's core and not yours. Go keeps its own folders.
GOCACHE=$(go env GOCACHE) GOMODCACHE=$(go env GOMODCACHE) GOPATH=$(go env GOPATH) GOENV=$(go env GOENV)
export GOCACHE GOMODCACHE GOPATH GOENV
log=$(mktemp)
summary=$(mktemp)
trap 'rm -f "$log" "$summary"' EXIT
HOME="$HERDR_TEST_E2E_HOME" go test -count=1 -timeout 30m -run '^TestE2E' "${skip[@]}" -v "$@" . 2>&1 | tee "$log"
status=${PIPESTATUS[0]}

passed=$(grep -c '^--- PASS: TestE2E' "$log" || true)
failed=$(grep -c '^--- FAIL: TestE2E' "$log" || true)
known=$(grep -c 'KNOWN ISSUE, not yet fixed' "$log" || true)
{
  if [[ "$mode" == "known" ]]; then
    printf '== known issues: %s still show, %s no longer show\n' "$failed" "$passed"
    grep '^--- FAIL: TestE2E' "$log" | sed 's/^--- FAIL: /   still shows: /'
    grep -o 'KNOWN ISSUE NO LONGER SHOWS: .*' "$log" | sed 's/^/   /'
  else
    printf '== end-to-end: %s passed, %s failed, %s known issues skipped (scripts/e2e.sh known runs them)\n' "$passed" "$failed" "$known"
    grep '^--- FAIL: TestE2E' "$log" | sed 's/^--- FAIL: /   failed: /'
    if [[ "$failed" != "0" ]]; then
      printf '   what each agent showed is under %s/<test>/\n' "${HERDR_TEST_E2E_ARTIFACTS:-.nsgo/e2e}"
    fi
  fi
} > "$summary"
printf '\n'
cat "$summary"
if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
  { printf '```\n'; cat "$summary"; printf '```\n'; } >> "$GITHUB_STEP_SUMMARY"
fi
if [[ "$mode" == "known" && "$passed" == "0" && "$failed" == "0" && "$status" == "0" ]]; then
  # No test is marked as a known issue: nothing to report.
  exit 0
fi
if [[ "$passed" == "0" && "$failed" == "0" ]]; then
  printf 'e2e: no scenario ran; check the build, the test names and the environment\n' >&2
  exit 1
fi
if [[ "$mode" == "known" ]]; then
  # These scenarios are expected to fail: the run is a report, not a gate.
  exit 0
fi
exit "$status"
