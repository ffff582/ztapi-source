#!/usr/bin/env bash
set -euo pipefail

# Drive the real startup loop without binding ports or waiting for a real database.
work=$(mktemp -d)
trap 'rm -f "$work/count" "$work/probe"; rmdir "$work"' EXIT
export work GITHUB_RUN_ID=42 GITHUB_RUN_ATTEMPT=1 GITHUB_JOB=fixture
export MYSQL_ROOT_PASSWORD=fixture-only MYSQL_DATABASE=fixture_db
docker() {
  case "$1" in
    image) [[ "$2" == inspect ]] ;;
    run)
      for arg in "$@"; do
        if [[ "$arg" == --health-cmd=* ]]; then printf '%s\n' "${arg#*=}" > "$work/probe"; fi
      done
      ;;
    inspect)
      local n
      read -r n < "$work/count"
      n=$((n + 1))
      echo "$n" > "$work/count"
      if [[ "$scenario" == unhealthy ]]; then echo unhealthy
      elif [[ "$scenario" == slow ]] && (( n >= 4 )); then echo healthy
      else echo starting; fi ;;
    logs) : ;;
    *) return 99 ;;
  esac
}
# Simulate a slow container engine: each polling cycle consumes a minute.
sleep() { SECONDS=$((SECONDS + 60)); }
export -f docker sleep
start() {
  echo 0 > "$work/count"
  scenario="$1" bash tools/ci-local-service.sh start mysql "$MYSQL_ROOT_PASSWORD" "$MYSQL_DATABASE"
}
start slow
[[ $(<"$work/count") -eq 4 ]]
if failure=$(start unhealthy 2>&1); then exit 1; fi
[[ "$failure" == *'mysql did not become healthy'* ]]
[[ $(<"$work/count") -eq 1 ]]
if failure=$(start never 2>&1); then exit 1; fi
[[ "$failure" == *'mysql did not become healthy'* ]]
reads=$(<"$work/count")
(( reads >= 4 && reads <= 6 ))

# Execute the exact health command captured from docker run. A client failure
# (including a bad password or a missing database) must never report healthy.
mysql() {
  [[ "$MYSQL_PWD" == "$MYSQL_ROOT_PASSWORD" ]] || return 2
  local arg tcp=0 host=0 db=0 sql=0 user=0
  for arg in "$@"; do
    case "$arg" in
      --protocol=TCP) tcp=1 ;;
      --host=127.0.0.1) host=1 ;;
      --database="$MYSQL_DATABASE") db=1 ;;
      '--execute=SELECT 1') sql=1 ;;
      --user=root) user=1 ;;
    esac
  done
  (( tcp && host && db && sql && user )) && [[ "$fixture_deny" == no ]]
}
export -f mysql
probe=$(<"$work/probe")
fixture_deny=no bash -c "$probe"
if fixture_deny=yes bash -c "$probe"; then exit 1; fi
