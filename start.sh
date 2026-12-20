#!/usr/bin/env bash

set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
FRONTEND_DIR="$ROOT_DIR/web"
LOG_DIR="$ROOT_DIR/logs"
# Default development ports; callers can override them explicitly.
FRONTEND_PORT="${FRONTEND_PORT:-3500}"
BACKEND_PORT="${BACKEND_PORT:-3501}"
# Preparing an unpartitioned log store can take longer than a regular boot.
backend_timeout="${STARTUP_TIMEOUT:-1800}"
STARTUP_TIMEOUT="${STARTUP_TIMEOUT:-300}"
DEV_TLS_DIR="$FRONTEND_DIR/.tls.local"
FRONTEND_PID=""
BACKEND_PID=""
TAIL_PID=""
REDIS_CONTAINER=""

require_command() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "缺少命令：$1" >&2
    exit 1
  fi
}

prepare_frontend() {
  if [[ ! -x "$ROOT_DIR/web/node_modules/.bin/rsbuild" ]]; then
    echo "前端依赖不存在，正在安装..."
    (
      cd "$ROOT_DIR/web"
      bun install --frozen-lockfile
    )
  fi

  if [[ ! -f "$FRONTEND_DIR/dist/index.html" ]]; then
    echo "正在创建本地开发嵌入入口..."
    mkdir -p "$FRONTEND_DIR/dist"
    printf '%s\n' \
      '<!doctype html><html><body>Development assets are served by the frontend dev server.</body></html>' \
      >"$FRONTEND_DIR/dist/index.html"
  fi
}

release_dev_ports() {
  local ports="$BACKEND_PORT,$FRONTEND_PORT" pids pid deadline
  pids=$(lsof -nP -tiTCP:"$ports" -sTCP:LISTEN 2>/dev/null || true)
  [[ -n "$pids" ]] || return 0
  if [[ ! -t 0 ]]; then
    echo "开发端口（${ports}）已被占用，非终端启动已退出，原进程保持运行。" >&2
    return 1
  fi

  # Snapshot both ports together. Never escalate to a new listener.
  for pid in $pids; do
    echo "正在停止开发端口（${ports}）上的原监听进程 PID ${pid}。"
    kill -TERM "$pid" 2>/dev/null || true
  done
  deadline=$((SECONDS + 5))
  while (( SECONDS < deadline )); do
    lsof -nP -tiTCP:"$ports" -sTCP:LISTEN >/dev/null 2>&1 || return 0
    sleep 0.2
  done
  for pid in $pids; do
    if lsof -nP -a -p "$pid" -tiTCP:"$ports" -sTCP:LISTEN >/dev/null 2>&1; then
      echo "原监听进程 PID $pid 未响应 SIGTERM，正在强制停止。"
      kill -KILL "$pid" 2>/dev/null || true
    fi
  done
  sleep 0.5
  if lsof -nP -tiTCP:"$ports" -sTCP:LISTEN >/dev/null 2>&1; then
    echo "开发端口（${ports}）仍被占用，本次启动已退出。" >&2
    return 1
  fi
}

wait_for_health() {
  local name="$1" port="$2" pid="$3" log_file="$4" endpoint="$5"
  local certificate="${6:-}" scheme=http host=127.0.0.1
  local curl_options=(--noproxy '*' --fail --silent --max-time 1)
  if [[ -n "$certificate" ]]; then
    scheme=https
    host=localhost
    curl_options+=(--cacert "$certificate" --resolve "localhost:$port:127.0.0.1")
  fi
  local deadline=$((SECONDS + STARTUP_TIMEOUT))
  local response
  while (( SECONDS < deadline )); do
    if ! kill -0 "$pid" 2>/dev/null; then
      echo "$name 启动失败，最近日志如下：" >&2
      tail -n 80 "$log_file" >&2 || true
      return 1
    fi
    if response=$(curl "${curl_options[@]}" "$scheme://$host:$port$endpoint"); then
      if [[ "$endpoint" != "/api/status" ]] || [[ "$response" =~ \"success\"[[:space:]]*:[[:space:]]*true ]]; then
        echo "$name 已启动：$scheme://localhost:$port"
        return 0
      fi
    fi
    sleep 0.5
  done
  echo "$name 在 ${STARTUP_TIMEOUT} 秒内未通过健康检查，最近日志如下：" >&2
  tail -n 80 "$log_file" >&2 || true
  return 1
}

# shellcheck disable=SC2329 # Called by the EXIT trap; it clears traps before exiting.
cleanup() {
  local exit_code=$?
  trap - EXIT INT TERM
  # Job control gives each launched job its own group, including go/bun children.
  # Signal only groups created by this invocation, even if a parent already died.
  local pid
  for pid in "$TAIL_PID" "$FRONTEND_PID" "$BACKEND_PID"; do
    [[ -z "$pid" ]] || kill -TERM -- "-$pid" 2>/dev/null || true
  done
  local deadline=$((SECONDS + 5)) alive
  while (( SECONDS < deadline )); do
    alive=false
    for pid in "$TAIL_PID" "$FRONTEND_PID" "$BACKEND_PID"; do
      if [[ -n "$pid" ]] && kill -0 -- "-$pid" 2>/dev/null; then alive=true; fi
    done
    if [[ "$alive" == false ]]; then break; fi
    sleep 0.1
  done
  for pid in "$TAIL_PID" "$FRONTEND_PID" "$BACKEND_PID"; do
    if [[ -n "$pid" ]]; then
      kill -KILL -- "-$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
    fi
  done
  if [[ -n "$REDIS_CONTAINER" ]]; then
    docker rm -f "$REDIS_CONTAINER" >/dev/null 2>&1 || true
  fi
  exit "$exit_code"
}

# ./start.sh --redis-only starts a disposable Redis for local integration tests.
if [[ "${1:-}" == "--redis-only" && $# == 1 ]]; then
  require_command docker
  trap 'cleanup' EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  REDIS_CONTAINER=$(docker run --detach --rm --publish 127.0.0.1::6379 redis:7-alpine redis-server --save "" --appendonly no)
  deadline=$((SECONDS + 30))
  until [[ "$(docker exec "$REDIS_CONTAINER" redis-cli ping 2>/dev/null)" == "PONG" ]]; do
    if (( SECONDS >= deadline )); then
      echo "本地 Redis 未通过健康检查。" >&2
      exit 1
    fi
    sleep 0.2
  done
  printf 'REDIS_CONN_STRING=redis://%s\n' "$(docker port "$REDIS_CONTAINER" 6379/tcp)"
  docker wait "$REDIS_CONTAINER" >/dev/null &
  wait "$!"
  exit
fi
postgres_service=postgres
postgres_database=yuan_gateway_dev
postgres_application=yuan-gateway-dev
backend_build_tags=yuan_gateway_local_dev
cn_mode=false
fast_reports=false
for arg in "$@"; do
  case "$arg" in
    cn)
      if [[ "$cn_mode" == false ]]; then
        cn_mode=true
        continue
      fi
      ;;
    --fast-reports)
      if [[ "$fast_reports" == false ]]; then
        fast_reports=true
        continue
      fi
      ;;
  esac
  echo "用法：./start.sh [cn] [--fast-reports]，或 ./start.sh --redis-only" >&2
  exit 1
done
if [[ "$cn_mode" == true ]]; then
  backend_timeout=$STARTUP_TIMEOUT
  postgres_service=postgres-cn
  postgres_database=yuan_gateway_dev_cn
  postgres_application=yuan-gateway-dev-cn
  export MONTH_ARCHIVE_PATH="${MONTH_ARCHIVE_PATH:-$ROOT_DIR/data/cn-history/months.sqlite}"
fi
if [[ "$fast_reports" == true ]]; then
  backend_build_tags+=,yuan_gateway_fast_reports
fi

require_command bun
require_command go
require_command lsof
require_command curl
require_command docker

if [[ ! "$STARTUP_TIMEOUT" =~ ^[1-9][0-9]{0,9}$ ]] || (( STARTUP_TIMEOUT > 2147483647 )); then
  echo "STARTUP_TIMEOUT 必须是 1 到 2147483647 的整数（秒）：$STARTUP_TIMEOUT" >&2
  exit 1
fi
for port in "$BACKEND_PORT" "$FRONTEND_PORT"; do
  if [[ ! "$port" =~ ^[1-9][0-9]{0,4}$ ]] || (( port > 65535 )); then
    echo "端口必须是 1 到 65535 的整数：$port" >&2
    exit 1
  fi
done
if [[ "$BACKEND_PORT" == "$FRONTEND_PORT" ]]; then
  echo "前后端端口不能相同。" >&2
  exit 1
fi

# Only enable local TLS on explicit request, even if certificates are present.
frontend_certificate=""
frontend_private_key=""
if [[ "${LOCAL_DEV_HTTPS:-0}" == 1 ]]; then
  frontend_certificate="$DEV_TLS_DIR/localhost.pem"
  frontend_private_key="$DEV_TLS_DIR/localhost-key.pem"
  if [[ ! -r "$frontend_certificate" || ! -r "$frontend_private_key" ]]; then
    echo "本地 HTTPS 需要可读取的 localhost.pem 和 localhost-key.pem：$DEV_TLS_DIR" >&2
    exit 1
  fi
fi

# Select the development database from its Compose service before launching either app.
dev_compose=(docker compose -p yuan-gateway -f "$ROOT_DIR/docker-compose.dev.yml")
if [[ -f "$ROOT_DIR/.env" ]]; then
  dev_compose+=(--env-file "$ROOT_DIR/.env")
fi
if ! "${dev_compose[@]}" up -d --wait --wait-timeout "$STARTUP_TIMEOUT" --no-recreate "$postgres_service"; then
  echo "yuan-gateway 的 $postgres_service 服务未就绪。" >&2
  exit 1
fi
if ! postgres_address=$("${dev_compose[@]}" port "$postgres_service" 5432) ||
  [[ ! "$postgres_address" =~ ^127\.0\.0\.1:[0-9]+$ ]]; then
  echo "无法获取 yuan-gateway 的 $postgres_service 服务在本机回环地址上发布的端口。" >&2
  exit 1
fi
postgres_port=${postgres_address##*:}
if [[ "$postgres_port" == "$BACKEND_PORT" || "$postgres_port" == "$FRONTEND_PORT" ]]; then
  echo "前后端端口不能占用 $postgres_service 发布端口：$postgres_port" >&2
  exit 1
fi
if ! postgres_password=$(
  # shellcheck disable=SC2016 # Expand the password inside the container.
  "${dev_compose[@]}" exec -T "$postgres_service" sh -c 'printf %s "$POSTGRES_PASSWORD"' |
    bun -e 'process.stdout.write(encodeURIComponent(await Bun.stdin.text()))'
) || [[ -z "$postgres_password" ]]; then
  echo "无法读取 yuan-gateway 的 $postgres_service 容器凭据。" >&2
  exit 1
fi
SQL_DSN="postgresql://yuan_gateway:$postgres_password@$postgres_address/$postgres_database?sslmode=disable&application_name=$postgres_application"
unset postgres_password

mkdir -p "$LOG_DIR"
# An older instance can keep writing to its open log file even after a new launch.
RUN_LOG_DIR=$(mktemp -d "$LOG_DIR/start-$BACKEND_PORT.XXXXXXXX")
BACKEND_LOG="$RUN_LOG_DIR/backend.log"
FRONTEND_LOG="$RUN_LOG_DIR/frontend.log"
echo "本次启动日志目录：$RUN_LOG_DIR"

# Validate the configuration and database before replacing either service.
release_dev_ports

# Bash can report signal exits between cleanup commands when job control is on.
trap 'cleanup 2>/dev/null' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
set -m

prepare_frontend

echo "正在启动后端，端口：$BACKEND_PORT"
if [[ "$fast_reports" == true ]]; then
  echo "本地日报快速模式已启用（轮间等待 0 秒，每批最多 100 条）"
fi
(
  cd "$ROOT_DIR"
  export SQL_DSN
  exec env PORT="$BACKEND_PORT" go run -tags "$backend_build_tags" .
) >>"$BACKEND_LOG" 2>&1 &
BACKEND_PID=$!

STARTUP_TIMEOUT="$backend_timeout" wait_for_health "后端" "$BACKEND_PORT" "$BACKEND_PID" "$BACKEND_LOG" "/api/status"

echo "正在启动前端，端口：$FRONTEND_PORT"
(
  cd "$FRONTEND_DIR"
  exec env VITE_REACT_APP_SERVER_URL="http://127.0.0.1:$BACKEND_PORT" \
    LOCAL_DEV_HTTPS_CERT="$frontend_certificate" LOCAL_DEV_HTTPS_KEY="$frontend_private_key" \
    bun run dev -- --host 127.0.0.1 --port "$FRONTEND_PORT"
) >>"$FRONTEND_LOG" 2>&1 &
FRONTEND_PID=$!

wait_for_health "前端" "$FRONTEND_PORT" "$FRONTEND_PID" "$FRONTEND_LOG" "/" "$frontend_certificate"

echo "持续监控前后端日志，按 Ctrl+C 停止服务。"
tail -n 100 -F "$BACKEND_LOG" "$FRONTEND_LOG" &
TAIL_PID=$!
while kill -0 "$BACKEND_PID" 2>/dev/null && kill -0 "$FRONTEND_PID" 2>/dev/null && kill -0 "$TAIL_PID" 2>/dev/null; do
  sleep 1
done
echo "前后端服务或日志监控已退出，正在清理本次启动的进程。" >&2
exit 1
