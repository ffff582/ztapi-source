#!/usr/bin/env bash
set -euo pipefail

action=${1:?start or stop required}
kind=${2:?mysql or redis required}
run_id=${GITHUB_RUN_ID:?GitHub run ID required}
attempt=${GITHUB_RUN_ATTEMPT:?GitHub run attempt required}
job=${GITHUB_JOB:?GitHub job required}
name="ztapi-ci-${kind}-${run_id}-${attempt}-${job}"

if [[ "$action" == stop ]]; then
  docker rm --force "$name" >/dev/null 2>&1 || true
  exit 0
fi
if [[ "$action" != start ]]; then
  echo "unsupported action: $action" >&2
  exit 1
fi

password=${3:?isolated CI password required}
ensure_cached_image() {
  if docker image inspect "$1" >/dev/null 2>&1; then
    return 0
  fi
  if [[ "${ZTAPI_CI_ALLOW_IMAGE_PULL:-false}" != true ]]; then
    echo "required isolated CI image is not cached: $1" >&2
    return 1
  fi
  docker pull "$1" >/dev/null
}

startup_timeout=120
case "$kind" in
  mysql)
    database=${4:?isolated CI database required}
    image=mysql:8.4
    ensure_cached_image "$image"
    # Cold initialization uses a temporary socket-only server before creating the test DB.
    startup_timeout=360
    docker run --pull=never --rm -d --name "$name" \
      --label ztapi-ci-service=true \
      -e "MYSQL_ROOT_PASSWORD=$password" -e "MYSQL_DATABASE=$database" \
      -p 127.0.0.1:3306:3306 \
      --health-cmd='MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql --protocol=TCP --host=127.0.0.1 --connect-timeout=3 --user=root --database="$MYSQL_DATABASE" --execute="SELECT 1" >/dev/null' \
      --health-start-period=4m \
      --health-interval=5s --health-timeout=5s --health-retries=20 \
      "$image" >/dev/null
    ;;
  redis)
    image=redis:7.4-alpine
    ensure_cached_image "$image"
    docker run --pull=never --rm -d --name "$name" \
      --label ztapi-ci-service=true \
      -e "REDIS_PASSWORD=$password" -p 127.0.0.1:6379:6379 \
      --health-cmd='REDISCLI_AUTH="$REDIS_PASSWORD" redis-cli ping' \
      --health-interval=5s --health-timeout=5s --health-retries=20 \
      "$image" redis-server --requirepass "$password" >/dev/null
    ;;
  *)
    echo "unsupported service: $kind" >&2
    exit 1
    ;;
esac

deadline=$((SECONDS + startup_timeout))
while (( SECONDS < deadline )); do
  status=$(docker inspect --format '{{.State.Health.Status}}' "$name" 2>/dev/null) || break
  if [[ "$status" == healthy ]]; then
    echo "$kind is healthy"
    exit 0
  fi
  if [[ "$status" == unhealthy ]]; then
    break
  fi
  sleep 2
done
echo "$kind did not become healthy" >&2
docker logs --tail 20 "$name" >&2
exit 1
