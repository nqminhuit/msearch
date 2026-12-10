#!/usr/bin/env bash
# Runs one crawl link and decides the next action (continue, publish, partial, limit, wait or stop).
set -euo pipefail

: "${STATE_DIR:?}" "${MAX_DURATION:?}" "${MIN_SPACING:?}" "${CHAIN:?}" "${MAX_CHAIN:?}"
HYMNCRAWL="${HYMNCRAWL:-./bin/hymncrawl}"
out="${GITHUB_OUTPUT:-/dev/null}"
db="$STATE_DIR/state.sqlite"

if ! command -v sqlite3 >/dev/null; then
  echo "::error::sqlite3 CLI is required but not installed"
  exit 1
fi

run_count() {
  [ -f "$db" ] || { echo 0; return; }
  sqlite3 "$db" 'SELECT count(*) FROM crawl_runs' 2>/dev/null || echo 0
}

# Prints the "waiting" list and succeeds only if the log has stop lines and every retry_at is in the future.
waiting_list() {
  local line src why at epoch now entries=""
  now=$(date -u +%s)
  while IFS= read -r line; do
    src=$(sed -n 's/.*source=\([^ ]*\).*/\1/p' <<<"$line")
    why=$(sed -n 's/.* reason=\([^ ]*\).*/\1/p' <<<"$line")
    at=$(sed -n 's/.* retry_at=\([^ ]*\).*/\1/p' <<<"$line")
    epoch=$(date -u -d "$at" +%s 2>/dev/null) || return 1
    [ "$epoch" -gt "$now" ] || return 1
    entries+="$src ($why until $at)"$'\n'
  done < <(grep 'source stopped for this run' "$log")
  [ -n "$entries" ] || return 1
  printf '%s' "$entries" | awk '!seen[$0]++' | paste -sd, - | sed 's/,/, /g'
}

before=$(run_count)
# Written early so the state is still cached if this step is cancelled by its timeout.
if [ -f "$db" ]; then echo "state_exists=true" >>"$out"; fi

# The log is kept to name stopped sources later; the output still streams to the job log.
log=$(mktemp "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/hymncrawl-log.XXXXXX")
trap 'rm -f "$log"' EXIT

status=0
"$HYMNCRAWL" -config config/sources.json -state "$db" -max-requests 20000 -max-duration "$MAX_DURATION" -min-spacing "$MIN_SPACING" 2>&1 | tee "$log" || status=${PIPESTATUS[0]}

if [ -f "$db" ]; then echo "state_exists=true" >>"$out"; else echo "state_exists=false" >>"$out"; fi

action=stop
index=""
reason=""
outcome=""
requests=0
after=$(run_count)

if [ "$status" -ne 0 ]; then
  reason="hymncrawl exited $status"
elif [ "$after" -ne $((before + 1)) ]; then
  reason="no new crawl_runs row"
else
  IFS='|' read -r outcome requests < <(sqlite3 "$db" \
    'SELECT outcome, request_count FROM crawl_runs ORDER BY started_at DESC, rowid DESC LIMIT 1')
  case "$outcome" in
    done)
      action="publish"
      index="complete"
      ;;
    max-duration | max-requests)
      if [ "$requests" -eq 0 ]; then
        reason="no progress: $outcome with 0 requests"
      elif [ $((CHAIN + 1)) -ge "$MAX_CHAIN" ]; then
        action="limit"
        index="partial"
        reason="chain limit reached after link $CHAIN"
      else
        action="continue"
        index="partial"
      fi
      ;;
    sources-stopped)
      if [ "$requests" -eq 0 ]; then
        if waiting=$(waiting_list); then
          action="wait"
          reason="sources waiting: $waiting"
        else
          reason="no progress: $outcome with 0 requests"
        fi
      else
        action="partial"
        index="partial"
        stopped=$(sed -n 's/.*source stopped for this run source=\([^ ]*\) reason=\([^ ]*\).*/\1 (\2)/p' "$log" \
          | awk '!seen[$0]++' | paste -sd, - | sed 's/,/, /g')
        reason="sources stopped: ${stopped:-unknown}"
      fi
      ;;
    *)
      reason="run outcome $outcome"
      ;;
  esac
fi

{
  echo "action=$action"
  echo "index=$index"
  echo "reason=$reason"
  echo "outcome=$outcome"
  echo "requests=$requests"
} >>"$out"

summary="crawl link $CHAIN: outcome=${outcome:-none} requests=$requests action=$action${reason:+ ($reason)}"
echo "$summary"
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then echo "$summary" >>"$GITHUB_STEP_SUMMARY"; fi

exit "$status"
