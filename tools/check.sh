#!/usr/bin/env bash
# Check the justfile interface, docs references, shell scripts and Go checks.
set -euo pipefail

ROOT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
readonly ROOT_DIR

main() {
    cd "$ROOT_DIR"
    check_justfile_interface
    check_docs
    check_shell_scripts
    check_go_format
    run_go_checks
}

check_justfile_interface() {
    local jf header listing recipe recipes
    jf=$(justfile_path)
    header=$(sed -n '/^#/!q; p' "$jf")
    listing=$(just --justfile "$jf" --list --unsorted --no-aliases)
    recipes=$(just --justfile "$jf" --summary)
    for recipe in $recipes; do
        if [[ $recipe != help ]] && ! grep -qE "^#[[:space:]]+${recipe}([[:space:]]|$)" <<<"$header"; then
            echo "justfile header does not list recipe: $recipe" >&2
            exit 1
        fi
        if [[ -z $(sed -n "s/^    ${recipe}\\( [^#]*\\)\\? # \\(.*\\)/\\2/p" <<<"$listing") ]]; then
            echo "recipe missing help comment: $recipe" >&2
            exit 1
        fi
    done
}

check_docs() {
    local names doc name missing=()
    names=" $(just --justfile "$(justfile_path)" --summary) $(sed -n 's/^alias \([a-z0-9_-]*\) .*/\1/p' "$(justfile_path)" | tr '\n' ' ') "
    for doc in README.md AGENTS.md; do
        if [[ ! -f $doc ]]; then
            echo "missing doc: $doc" >&2
            exit 1
        fi
        if ! grep -q 'just' "$doc"; then
            echo "$doc never mentions just" >&2
            exit 1
        fi
        while IFS= read -r name; do
            if [[ -n $name && $names != *" $name "* ]]; then
                missing+=("$doc:$name")
            fi
        done < <(doc_just_commands "$doc")
    done
    if ((${#missing[@]})); then
        echo "docs name missing recipes: ${missing[*]}" >&2
        exit 1
    fi
}

check_shell_scripts() {
    local script
    while IFS= read -r script; do
        bash -n "$script"
        if command -v shellcheck >/dev/null 2>&1; then
            shellcheck "$script"
        fi
    done < <(find tools -type f -name '*.sh' | sort)
}

check_go_format() {
    local unformatted
    unformatted=$(gofmt -l cmd internal)
    if [[ -n $unformatted ]]; then
        echo "gofmt needed in: $unformatted (run: go fmt ./...)" >&2
        exit 1
    fi
}

run_go_checks() {
    go build ./...
    go vet ./...
    go test ./...
}

justfile_path() {
    local f
    for f in justfile Justfile .justfile; do
        if [[ -f $f ]]; then
            echo "$f"
            return
        fi
    done
    echo "no justfile found" >&2
    exit 1
}

doc_just_commands() {
    grep -oE '`just [a-z][a-z0-9_-]*' "$1" 2>/dev/null | sed 's/^`just //' || true
    awk '
        /^[[:space:]]*```/ { in_code = !in_code; next }
        in_code && /^[[:space:]]*just [a-z]/ { print $2 }
    ' "$1" 2>/dev/null || true
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
    main "$@"
fi
