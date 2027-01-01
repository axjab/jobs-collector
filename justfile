# jobs-collector: watch configured job sources, dedup per source, and deliver posting events atomically
#
#   help                          show this list
#   build                         build bin/jobs-collector
#   test [pkgs...]                run Go tests (default: ./...)
#   check                         verify interface, docs, scripts, gofmt, build, vet and tests
#   run [loop|once|full] [CONFIG] | [--source <id>] [--fresh] <url> run daemon, targeted URL, or interactive prompt
#   notify-test [CONFIG] [--url URL] [--type TYPE] send one real test notification
#   release                       publish a GitHub release through an interactive wizard
#   clean                         remove build artifacts
#
# Settings: CONFIG is a path to a .yaml, .yml, or .json config file; see etc/config.yaml.
# State and spool paths live in that config, not in this justfile.

set shell := ["bash", "-euo", "pipefail", "-c"]

# Show this list
help:
    @just --justfile {{ quote(justfile()) }} --list --unsorted --no-aliases

# Build bin/jobs-collector
build:
    @mkdir -p bin
    @go build -o bin/jobs-collector ./cmd/jobs-collector

# Run Go tests (default ./...)
[positional-arguments]
test *pkgs:
    @if [[ $# -eq 0 ]]; then go test ./...; else go test "$@"; fi

# Check interface, docs, formatting, build, vet and tests
[no-exit-message]
check:
    @tools/check.sh

# Run with visible validation, a targeted posting URL, or interactive no-arg prompt
[no-exit-message]
[positional-arguments]
run *args: build
    @exec tools/run.sh "$@"

# Send one real test notification through configured/default ntfy URL
[no-exit-message]
[positional-arguments]
notify-test *args:
    @go run ./cmd/jobs-collector-notify "$@"

# Publish a GitHub release through an interactive wizard
[no-exit-message]
[positional-arguments]
release *args:
    @exec tools/release.sh "$@"

# Remove build artifacts
clean:
    @rm -rf bin
