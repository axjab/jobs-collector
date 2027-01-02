#!/usr/bin/env bash
# Install the built binary and the systemd unit. Does not create the service
# account or config, and does not enable or start anything (docs/INSTALL.md).
# DESTDIR=<dir> stages the files there without root.
set -euo pipefail

ROOT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
readonly ROOT_DIR
readonly DESTDIR=${DESTDIR:-}
readonly BIN_PATH="$DESTDIR/usr/local/bin/jobs-collector"
readonly UNIT_PATH="$DESTDIR/etc/systemd/system/jobs-collector.service"

main() {
    local as_root=()
    if [[ -z $DESTDIR ]] && ((EUID != 0)); then
        as_root=(sudo)
    fi
    cd "$ROOT_DIR"
    "${as_root[@]}" install -D -m 0755 bin/jobs-collector "$BIN_PATH"
    # An edited unit is kept beside the new one as a numbered backup.
    "${as_root[@]}" install -D -C --backup=numbered -m 0644 svc/jobs-collector.service "$UNIT_PATH"
    echo "installed $BIN_PATH"
    echo "installed $UNIT_PATH"
    if [[ -z $DESTDIR ]]; then
        "${as_root[@]}" systemctl daemon-reload
        echo "a running service keeps the old binary until: sudo systemctl restart jobs-collector"
        echo "first install: create the service account and config (docs/INSTALL.md), then:"
        echo "  sudo systemctl enable --now jobs-collector"
    fi
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
    main "$@"
fi
