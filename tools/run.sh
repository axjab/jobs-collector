#!/usr/bin/env bash
# Run the built daemon: visible validation then run, or interactive no-arg.
set -euo pipefail

ROOT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
readonly ROOT_DIR
readonly BIN="$ROOT_DIR/bin/jobs-collector"

main() {
    require_binary
    cd "$ROOT_DIR"
    if uses_targeted_run_args "$@"; then
        run_targeted_args "$@"
    else
        run_daemon_args "$@"
    fi
}

uses_targeted_run_args() {
    (( $# > 0 )) || return 1
    [[ $1 == -* || $1 == http://* || $1 == https://* ]]
}

run_targeted_args() {
    local config
    config=$(flag_config_path "$@")
    if [[ -n $config ]]; then
        "$BIN" validate --config "$config"
    fi
    exec "$BIN" run "$@"
}

flag_config_path() {
    while (( $# > 0 )); do
        case $1 in
            --config)
                if (( $# < 2 )); then
                    return 0
                fi
                printf '%s' "$2"
                return 0
                ;;
            --config=*)
                printf '%s' "${1#--config=}"
                return 0
                ;;
        esac
        shift
    done
}

run_daemon_args() {
    local mode config
    parse_args "$@"
    if [[ -z $config ]]; then
        exec "$BIN"
    fi
    "$BIN" validate --config "$config"
    case "$mode" in
        loop) exec "$BIN" run --config "$config" ;;
        once) exec "$BIN" run --config "$config" --once ;;
        full) exec "$BIN" run --config "$config" --once --full ;;
    esac
}

parse_args() {
    local first=${1:-}
    local second=${2:-}
    if (( $# > 2 )); then
        usage
    fi
    if (( $# == 0 )); then
        mode=loop
        config=""
        return
    fi
    if [[ -z $second ]]; then
        if [[ $first == loop || $first == once || $first == full ]]; then
            usage
        fi
        mode=loop
        config=$first
        return
    fi
    mode=$first
    config=$second
    case "$mode" in
        loop|once|full) ;;
        *) usage ;;
    esac
}

usage() {
    echo "usage: just run [loop|once|full] [config] | [--config <path>] [--source <id>] [--fresh] <posting-url>" >&2
    exit 2
}

require_binary() {
    if [[ ! -x $BIN ]]; then
        echo "missing $BIN; run: just build" >&2
        exit 1
    fi
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
    main "$@"
fi
