#!/usr/bin/env bash
# Start, check and stop a background daemon against a local fake job site.
# Notifications are off and nothing outside a temporary directory is written.
set -euo pipefail

ROOT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
readonly ROOT_DIR
readonly BIN="$ROOT_DIR/bin/jobs-collector"

work=""
web_pid=""

main() {
    # Environment overrides would replace the isolated settings below.
    unset "${!JOBS_COLLECTOR_@}"
    work=$(mktemp -d)
    trap cleanup EXIT
    start_fake_site
    write_config "$(fake_site_port)"

    step "run -d" 0 "running in background" run -d
    step "run -d again" 1 "already running" run -d
    step "doctor" 0 "running in background" doctor
    step "logs" 0 "daemon started" logs
    step "stop" 0 "stopped (pid" stop
    step "stop again" 0 "not running" stop
    echo "smoke: passed"
}

start_fake_site() {
    mkdir "$work/www"
    python3 -u -m http.server 0 --bind 127.0.0.1 --directory "$work/www" >"$work/web.log" 2>&1 &
    web_pid=$!
}

fake_site_port() {
    local port attempt
    for ((attempt = 0; attempt < 50; attempt++)); do
        port=$(sed -n 's/^Serving HTTP on .* port \([0-9]*\) .*/\1/p' "$work/web.log")
        if [[ -n $port ]]; then
            echo "$port"
            return
        fi
        sleep 0.1
    done
    echo "smoke: fake site did not start:" >&2
    cat "$work/web.log" >&2
    return 1
}

write_config() {
    cat >"$work/config.yaml" <<EOF
paths: { state_dir: "$work/state", spool_dir: "$work/spool" }
http: { user_agent: smoke, request_timeout_seconds: 5, max_retries: 0 }
polling: { fast_interval_seconds: 45, full_interval_seconds: 3600 }
home: { lat: 45.4112, lon: -75.6981, country: CA }
notifications: { channels: [] }
health: { addr: "127.0.0.1:0" }
filter: { include: [ { field: distance, within: 100 } ] }
sources:
  - id: rbc
    type: rbc
    options:
      base_url: "http://127.0.0.1:$1"
      slices: [ { name: smoke, selected_fields: { city: [OTTAWA] } } ]
EOF
}

# step NAME WANT_EXIT WANT_TEXT ARGS...
step() {
    local name=$1 want_code=$2 want_text=$3 output code=0
    shift 3
    output=$("$BIN" "$@" --config "$work/config.yaml" 2>&1) || code=$?
    if ((code != want_code)) || [[ $output != *"$want_text"* ]]; then
        printf 'smoke: %s: exit %d (want %d with "%s")\n%s\n' \
            "$name" "$code" "$want_code" "$want_text" "$output" >&2
        exit 1
    fi
    printf 'ok  %-13s exit %d\n' "$name" "$code"
}

cleanup() {
    if [[ -f $work/config.yaml ]]; then
        "$BIN" stop --config "$work/config.yaml" >/dev/null 2>&1 || true
    fi
    if [[ -n $web_pid ]]; then
        kill "$web_pid" 2>/dev/null || true
    fi
    rm -rf "$work"
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
    main "$@"
fi
