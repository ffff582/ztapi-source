#!/usr/bin/env bash
set -euo pipefail
umask 077

action=${1:?usage: ztapi-release-control.sh finalize|rollback RELEASE_COMMIT RELEASE_EXECUTION_ID}
release_commit=${2:?usage: ztapi-release-control.sh finalize|rollback RELEASE_COMMIT RELEASE_EXECUTION_ID}
release_execution_id=${3:?usage: ztapi-release-control.sh finalize|rollback RELEASE_COMMIT RELEASE_EXECUTION_ID}
[[ "$release_commit" =~ ^[0-9a-f]{40}$ ]]
[[ "$release_execution_id" =~ ^[0-9]+-[0-9]+$ ]]
receipt_dir="/opt/ztapi/release-receipts/$release_commit/$release_execution_id"
state_file="$receipt_dir/rollback-state.env"
watchdog_unit="ztapi-release-watchdog-${release_commit:0:12}-$release_execution_id"
watchdog_timer="$watchdog_unit.timer"
lock_file="/opt/ztapi/release-receipts/release-control.lock"
active_execution_file="/opt/ztapi/release-receipts/active-execution.env"
mkdir -p "$receipt_dir"
exec 9>"$lock_file"
flock 9
if [ "$action" = finalize ] && [ -s "$receipt_dir/rollback.receipt" ]; then
  echo "release $release_commit was already rolled back; refusing to finalize" >&2
  exit 1
fi
if [ "$action" = finalize ] && [ -s "$receipt_dir/completed.receipt" ]; then
  exit 0
fi
if [ "$action" = rollback ] && \
  { [ -s "$receipt_dir/rollback.receipt" ] || [ -s "$receipt_dir/completed.receipt" ]; }; then
  exit 0
fi
if [ ! -s "$active_execution_file" ] ||
  ! grep -Fxq "commit=$release_commit" "$active_execution_file" ||
  ! grep -Fxq "execution_id=$release_execution_id" "$active_execution_file"; then
  if [ "$action" = rollback ]; then
    echo "release execution $release_execution_id is no longer active; skipping stale rollback" >&2
    exit 0
  fi
  echo "release execution $release_execution_id is no longer active; refusing to finalize" >&2
  exit 1
fi
if [ ! -s "$state_file" ]; then
  echo "release control state is missing for $release_commit" >&2
  exit 1
fi
# shellcheck disable=SC1090
. "$state_file"
test "$ZTAPI_RELEASE_VERSION" = "$release_commit"
test "$ZTAPI_RELEASE_EXECUTION_ID" = "$release_execution_id"
# Docker Compose gives the calling environment precedence over --env-file.
# The state file is only used for identity checks above; rollback must use the
# backed-up runtime environment without inheriting the failed release metadata.
unset ZTAPI_RELEASE_VERSION ZTAPI_SOURCE_COMMIT ZTAPI_SOURCE_TAG ZTAPI_SERVER_IMAGE ZTAPI_NGINX_IMAGE

current_server_image=${current_server_image:-}
current_nginx_image=${current_nginx_image:-}

write_receipt() {
  phase=$1
  detail=${2:-}
  receipt_tmp="$receipt_dir/$phase.receipt.tmp"
  {
    printf 'commit=%s\n' "$release_commit"
    printf 'phase=%s\n' "$phase"
    printf 'at_utc=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    printf 'detail=%s\n' "$detail"
  } > "$receipt_tmp"
  chmod 0600 "$receipt_tmp"
  mv "$receipt_tmp" "$receipt_dir/$phase.receipt"
}

run_release_cleanup() {
  cleanup=/usr/local/lib/ztapi-maintenance/ztapi_cleanup.py
  if [ -f "$cleanup" ]; then
    /usr/bin/python3 "$cleanup" --apply > "$receipt_dir/cleanup.json" ||
      printf 'cleanup deferred; active release and rollback resources retained\n' >&2
  fi
}

stop_watchdog() {
  systemctl stop "$watchdog_timer" >/dev/null 2>&1 || true
  systemctl reset-failed "$watchdog_timer" "$watchdog_unit.service" >/dev/null 2>&1 || true
}

remove_rollback_tags() {
  short_commit="${release_commit:0:12}"
  for candidate in \
    "ztapi-server:rollback-${short_commit}" \
    "ztapi-nginx:rollback-${short_commit}" \
    "ztapi-server:rollback-${release_execution_id}" \
    "ztapi-nginx:rollback-${release_execution_id}"; do
    if docker image inspect "$candidate" >/dev/null 2>&1; then
      docker image rm "$candidate" >/dev/null 2>&1 || true
    fi
  done
}

restore_registration_options() {
  registration_restore_marker="$receipt_dir/registration-options-restored"
  if [ -s "$registration_restore_marker" ]; then
    return 0
  fi
  test "${previous_register_enabled:-}" = true || test "$previous_register_enabled" = false
  test "${previous_password_register_enabled:-}" = true || test "$previous_password_register_enabled" = false
  printf "INSERT INTO options (\`key\`, \`value\`) VALUES ('RegisterEnabled','%s'),('PasswordRegisterEnabled','%s') ON DUPLICATE KEY UPDATE \`value\`=VALUES(\`value\`);\n" \
    "$previous_register_enabled" "$previous_password_register_enabled" |
    docker compose --env-file /opt/ztapi/.env \
      -f /opt/ztapi/deploy/docker/docker-compose.prod.yml \
      exec -T mysql sh -c \
        'exec mysql --user="$MYSQL_USER" --password="$MYSQL_PASSWORD" "$MYSQL_DATABASE"'
  printf 'restored_at_utc=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$registration_restore_marker.tmp"
  chmod 0600 "$registration_restore_marker.tmp"
  mv "$registration_restore_marker.tmp" "$registration_restore_marker"
}

restore_gemini_rollout_state() {
  if [ "${gemini_rollout_state_captured:-false}" != true ]; then
    return 0
  fi
  gemini_restore_marker="$receipt_dir/gemini-rollout-restored"
  if [ -s "$gemini_restore_marker" ]; then
    return 0
  fi
  test -s "${gemini_channel_backup:-}"
  compose=(docker compose --env-file /opt/ztapi/.env -f /opt/ztapi/deploy/docker/docker-compose.prod.yml)
  "${compose[@]}" exec -T mysql sh -c \
    'exec mysql --user="$MYSQL_USER" --password="$MYSQL_PASSWORD" "$MYSQL_DATABASE"' < "$gemini_channel_backup"
  if [ "${gemini_was_published:-false}" != true ]; then
    "${compose[@]}" exec -T mysql sh -c \
      'mysql --user="$MYSQL_USER" --password="$MYSQL_PASSWORD" "$MYSQL_DATABASE"' <<'SQL'
UPDATE ztapi_model_configs
SET published = 0,
    publication_snapshot_id = 0,
    enabled_groups = '[]',
    version = version + 1,
    updated_at = UNIX_TIMESTAMP()
WHERE source_model = 'gemini-2.5-flash-image'
  AND published = 1;
SQL
  fi
  printf 'restored_at_utc=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$gemini_restore_marker.tmp"
  chmod 0600 "$gemini_restore_marker.tmp"
  mv "$gemini_restore_marker.tmp" "$gemini_restore_marker"
}

restore_media_publication_state() {
  if [ "${media_publication_state_captured:-false}" != true ]; then
    return 0
  fi
  media_restore_marker="$receipt_dir/media-publications-restored"
  if [ -s "$media_restore_marker" ]; then
    return 0
  fi
  test -s "${media_publication_backup:-}"
  docker compose --env-file /opt/ztapi/.env \
    -f /opt/ztapi/deploy/docker/docker-compose.prod.yml \
    exec -T mysql sh -c \
      'exec mysql --user="$MYSQL_USER" --password="$MYSQL_PASSWORD" "$MYSQL_DATABASE"' \
      < "$media_publication_backup"
  printf 'restored_at_utc=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$media_restore_marker.tmp"
  chmod 0600 "$media_restore_marker.tmp"
  mv "$media_restore_marker.tmp" "$media_restore_marker"
}

verify_runtime() {
  for container in ztapi-server-1 ztapi-nginx-1 ztapi-mysql-1 ztapi-redis-1; do
    test "$(docker inspect --format '{{.State.Status}}' "$container")" = running
    test "$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$container")" = healthy
  done
}

case "$action" in
  finalize)
    stop_watchdog
    if [ "${ZTAPI_NO_PAID_ACCEPTANCE:-false}" = true ]; then
      write_receipt completed "external_acceptance=no_paid"
    else
      write_receipt completed "external_acceptance=passed"
    fi
    run_release_cleanup
    rm -f "${gemini_channel_backup:-}"
    rm -f "${media_publication_backup:-}"
    rm -f "$state_file"
    rm -f "$active_execution_file"
    ;;
  rollback)
    stop_watchdog
    rollback_status=0
    if [ "${had_previous_release:-false}" = true ]; then
      test -s "$release_backup"
      test -s "$env_backup"
      rollback_dir=$(mktemp -d /tmp/ztapi-external-rollback.XXXXXX)
      tar -xzf "$release_backup" -C "$rollback_dir"
      rsync -a --chown=root:root --delete \
        --exclude='.env' --exclude='tls/' --exclude='backups/' --exclude='release-receipts/' \
        "$rollback_dir/" /opt/ztapi/
      install -m 0600 "$env_backup" /opt/ztapi/.env
      rm -rf "$rollback_dir"
      compose=(docker compose --env-file /opt/ztapi/.env -f /opt/ztapi/deploy/docker/docker-compose.prod.yml)
      "${compose[@]}" up -d mysql redis --wait --wait-timeout 180
      restore_media_publication_state
      restore_gemini_rollout_state
      restore_registration_options
      compose_restore_status=0
      ( "${compose[@]}" up -d --force-recreate server --wait --wait-timeout 180 &&
        "${compose[@]}" up -d --force-recreate nginx --wait --wait-timeout 120 ) || compose_restore_status=$?
      restore_mode=previous_release
      if [ "$compose_restore_status" -ne 0 ] || ! verify_runtime; then
        test -n "$current_server_image"
        test -n "$current_nginx_image"
        forward_compat_compose=(env \
          -u ZTAPI_RELEASE_VERSION \
          -u ZTAPI_SOURCE_COMMIT \
          -u ZTAPI_SOURCE_TAG \
          -u ZTAPI_SERVER_IMAGE \
          -u ZTAPI_NGINX_IMAGE \
          ZTAPI_SERVER_IMAGE="$current_server_image" \
          ZTAPI_NGINX_IMAGE="$current_nginx_image" \
          docker compose --env-file /opt/ztapi/.env \
          -f /opt/ztapi/deploy/docker/docker-compose.prod.yml)
        "${forward_compat_compose[@]}" up -d --force-recreate server --wait --wait-timeout 180
        "${forward_compat_compose[@]}" up -d --force-recreate nginx --wait --wait-timeout 120
        verify_runtime
        restore_mode=forward_compatible_current_images
        echo "release rollback used current images after previous release restore failed with status $compose_restore_status" >&2
      fi
    else
      # The first unlock still mutates the persistent options table. Restore it
      # while the new MySQL stack is available, then remove the unaccepted stack.
      restore_media_publication_state || rollback_status=$?
      restore_gemini_rollout_state || rollback_status=$?
      restore_registration_options || rollback_status=$?
      docker compose --env-file /opt/ztapi/.env \
        -f /opt/ztapi/deploy/docker/docker-compose.prod.yml down --remove-orphans || rollback_status=$?
      if [ "${host_nginx_was_active:-false}" = true ]; then
        systemctl enable --now nginx || rollback_status=$?
      fi
    fi
    if [ -s "${unrelated_before:-}" ]; then
      unrelated_after="$receipt_dir/unrelated-containers.external-rollback.json"
      docker inspect deploy-api-1 deploy-database-1 kuaiyi-database-1 |
        jq -S -c '[.[] | {id:.Id,name:.Name,image:.Image,state:.State.Status,health:(.State.Health.Status // "none"),started_at:.State.StartedAt,restart_count:.RestartCount}] | sort_by(.name)' \
        > "$unrelated_after" || rollback_status=$?
      chmod 0600 "$unrelated_after"
      cmp -s "$unrelated_before" "$unrelated_after" || rollback_status=$?
    fi
    test "$rollback_status" -eq 0
    write_receipt rollback "external_acceptance=failed restore_status=$rollback_status restore_mode=${restore_mode:-not_applicable}"
    remove_rollback_tags
    rm -f "${gemini_channel_backup:-}"
    rm -f "${media_publication_backup:-}"
    rm -f "$receipt_dir/gemini-rollout-restored" "$receipt_dir/media-publications-restored" "$receipt_dir/registration-options-restored"
    rm -f "$state_file"
    rm -f "$active_execution_file"
    ;;
  *)
    echo "unknown release-control action: $action" >&2
    exit 2
    ;;
esac
