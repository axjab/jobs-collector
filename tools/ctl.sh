#!/usr/bin/env bash
# Run doctor, stop or logs, accepting a leading config path like `just run`.
set -euo pipefail

ROOT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
readonly ROOT_DIR
readonly BIN="$ROOT_DIR/bin/jobs-collector"

main() {
    local command=$1
    shift
    cd "$ROOT_DIR"
    if (($# > 0)) && [[ $1 != -* ]]; then
        local config=$1
        shift
        exec "$BIN" "$command" --config "$config" "$@"
    fi
    exec "$BIN" "$command" "$@"
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
    main "$@"
fi
