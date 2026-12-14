#!/usr/bin/env bash
# Always use a fresh isolated PG. Never forward an operator-supplied application DSN.
set -euo pipefail
cd "$(dirname "$0")/.."
unset SQL_DSN LOG_SQL_DSN TEST_BILLING_REPORT_DSN
image=postgres:18.4-alpine
work=$(mktemp -d)
container=
cleanup_report_fixture() {
    if [[ -n "$container" ]]; then docker stop "$container" >/dev/null; fi
    rm -f "$work/relay.test"
    rmdir "$work"
}
trap cleanup_report_fixture EXIT
args=(-p 127.0.0.1::5432)
case "${1:-host}" in
    host) ;;
    linux)
        # Share only the network namespace of the disposable DB. On Docker
        # Desktop this keeps every database call inside the Linux VM.
        case "$(docker info --format '{{.Architecture}}')" in
            aarch64|arm64) arch=arm64 ;;
            x86_64|amd64) arch=amd64 ;;
            *) echo "Unsupported Docker architecture" >&2; exit 1 ;;
        esac
        GOOS=linux GOARCH=$arch CGO_ENABLED=0 go test -tags reportbench -c -o "$work/relay.test" ./router
        args=(--network bridge)
        ;;
    *) echo "Usage: $0 [host|linux]" >&2; exit 2 ;;
esac
POSTGRES_PASSWORD=$(openssl rand -hex 18)
export POSTGRES_PASSWORD
container=$(docker run --rm -d "${args[@]}" -e POSTGRES_PASSWORD -e POSTGRES_DB=report_api_acceptance "$image")
for attempt in {1..30}; do
    if docker exec "$container" pg_isready -h 127.0.0.1 -U postgres -d report_api_acceptance >/dev/null; then
        break
    fi
    sleep 1
done
port=5432
if [[ ! -f "$work/relay.test" ]]; then
    port=$(docker port "$container" 5432/tcp | cut -d: -f2)
fi
export TEST_REPORT_API_DSN="postgresql://postgres:${POSTGRES_PASSWORD}@127.0.0.1:${port}/report_api_acceptance?sslmode=disable"
unset POSTGRES_PASSWORD
run_report_fixture() {
    if [[ -f "$work/relay.test" ]]; then
        docker run --rm --network "container:$container" -v "$work:/work:ro" -e TEST_REPORT_API_DSN \
            -e REPORT_BENCH_BILLING -e REPORT_BENCH_MONTHS -e REPORT_BENCH_LIMIT -e REPORT_BENCH_PARTITION_LOGS -e TZ=Asia/Shanghai --entrypoint /work/relay.test "$image" \
            -test.run '^TestReportAPIIsolation$' -test.v -test.timeout 35m
    else
        go test -tags reportbench ./router -run '^TestReportAPIIsolation$' -count=1 -v -timeout 35m
    fi
}
# Keep raw request logs and fixture credentials out of acceptance records.
run_report_fixture 2>&1 |
    grep --line-buffered -E '^(--- (PASS|FAIL|SKIP)|ok[[:space:]]|FAIL|#)|report_(api|continuous|reclamation)_postgres_test.go:[0-9]+: (round=|pooled |reconciled=|pressure |comparison snapshot ended early|[a-z]+ P[0-9]+ above budget|throughput below budget)|Error Trace:|daily report yielded to resource pressure'
