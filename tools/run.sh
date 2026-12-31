#!/usr/bin/env bash
# Run the built daemon in loop, once, or full mode.
set -euo pipefail

ROOT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
readonly ROOT_DIR
readonly BIN="$ROOT_DIR/bin/jobs-collector"

main() {
    local mode config
    parse_args "$@"
    require_binary
    cd "$ROOT_DIR"
    case "$mode" in
        loop) exec "$BIN" --config "$config" ;;
        once) exec "$BIN" --config "$config" --once ;;
        full) exec "$BIN" --config "$config" --once --full ;;
    esac
}

parse_args() {
    local first=${1:-}
    local second=${2:-}
    if (( $# > 2 )) || [[ -z $first ]]; then
        usage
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
    echo "usage: just run [loop|once|full] <config>" >&2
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
