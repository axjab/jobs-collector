#!/usr/bin/env bash
# Interactive wizard for publishing a GitHub release with gh.
set -euo pipefail

ROOT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
readonly ROOT_DIR

DRY_RUN=0
ASSET_PATH="bin/jobs-collector"

main() {
    parse_args "$@"
    cd "$ROOT_DIR"
    require_tools
    check_auth
    check_clean_tree

    local repo tag target title notes prerelease attach_binary proceed
    repo=$(repo_slug)
    prompt_tag "$repo" tag
    prompt_target "$repo" target
    prompt_title "$tag" title
    prompt_notes notes
    prompt_yesno "Mark as a pre-release?" y prerelease
    prompt_yesno "Build and attach $ASSET_PATH?" y attach_binary

    local asset=""
    if [[ $attach_binary == 1 ]]; then
        asset=$ASSET_PATH
        if [[ $DRY_RUN == 1 ]]; then
            echo "Dry run: would build $asset via: just build"
        else
            echo "Building $asset..."
            just build
        fi
    fi

    print_summary "$repo" "$tag" "$target" "$title" "$notes" "$prerelease" "$asset"
    if [[ $DRY_RUN == 1 ]]; then
        print_command "$repo" "$tag" "$target" "$title" "$notes" "$prerelease" "$asset"
        echo "Dry run: release not published."
        return
    fi

    prompt_yesno "Publish release $tag to $repo?" n proceed
    if [[ $proceed != 1 ]]; then
        echo "Aborted." >&2
        exit 1
    fi
    run_publish "$repo" "$tag" "$target" "$title" "$notes" "$prerelease" "$asset"
}

parse_args() {
    while (($# > 0)); do
        case "$1" in
            -h|--help)
                usage
                exit 0
                ;;
            --dry-run)
                DRY_RUN=1
                ;;
            *)
                echo "unknown argument: $1" >&2
                usage >&2
                exit 2
                ;;
        esac
        shift
    done
}

usage() {
    cat <<'EOF'
usage: just release [--dry-run]

Interactive wizard that publishes a GitHub release for this repository via gh.
Prompts for the tag, target branch/commit, title, notes, pre-release flag, and
whether to build and attach bin/jobs-collector, then asks for confirmation.
--dry-run shows the release summary and gh command without building or publishing.
EOF
}

require_tools() {
    local tool
    for tool in git gh just; do
        if ! command -v "$tool" >/dev/null 2>&1; then
            echo "missing required command: $tool" >&2
            exit 1
        fi
    done
}

check_auth() {
    if ! gh api user >/dev/null 2>&1; then
        echo "gh is not authenticated; run: gh auth login" >&2
        exit 1
    fi
}

check_clean_tree() {
    local proceed
    if [[ -n $(git status --porcelain) ]]; then
        git status --short >&2
        prompt_yesno "Working tree has uncommitted changes; the tag will not include them. Continue?" n proceed
        if [[ $proceed != 1 ]]; then
            echo "Aborted." >&2
            exit 1
        fi
    fi
}

repo_slug() {
    local slug
    if slug=$(gh repo view --json nameWithOwner --jq .nameWithOwner 2>/dev/null) && [[ -n $slug ]]; then
        printf '%s\n' "$slug"
        return
    fi
    echo "cannot determine GitHub repository; set GH_REPO=owner/repo" >&2
    exit 1
}

prompt_tag() {
    local repo=$1 tag_name
    while true; do
        read -r -p "Release tag (e.g. v0.1.0): " tag_name || abort
        if [[ -z $tag_name || $tag_name =~ [[:space:]] ]]; then
            echo "Tag must be non-empty and contain no whitespace." >&2
            continue
        fi
        if gh api "repos/$repo/git/ref/tags/$tag_name" >/dev/null 2>&1; then
            echo "Tag $tag_name already exists on GitHub; choose another." >&2
            continue
        fi
        printf -v "$2" '%s' "$tag_name"
        return
    done
}

prompt_target() {
    local repo=$1 default_branch value
    default_branch=$(gh repo view "$repo" --json defaultBranchRef --jq .defaultBranchRef.name)
    read -r -p "Target branch or commit [$default_branch]: " value || abort
    printf -v "$2" '%s' "${value:-$default_branch}"
}

prompt_title() {
    local tag=$1 value
    read -r -p "Release title [$tag]: " value || abort
    printf -v "$2" '%s' "${value:-$tag}"
}

prompt_notes() {
    local value
    read -r -p "Release notes (blank = GitHub-generated): " value || abort
    printf -v "$1" '%s' "$value"
}

prompt_yesno() {
    local question=$1 default=$2 varname=$3 answer
    while true; do
        if [[ $default == y ]]; then
            read -r -p "$question [Y/n]: " answer || abort
            answer=${answer:-y}
        else
            read -r -p "$question [y/N]: " answer || abort
            answer=${answer:-n}
        fi
        case "$answer" in
            [yY]|[yY][eE][sS])
                printf -v "$varname" 1
                return
                ;;
            [nN]|[nN][oO])
                printf -v "$varname" 0
                return
                ;;
            *)
                echo "Please answer y or n." >&2
                ;;
        esac
    done
}

abort() {
    echo
    echo "Aborted." >&2
    exit 1
}

print_summary() {
    local repo=$1 tag=$2 target=$3 title=$4 notes=$5 prerelease=$6 asset=$7
    echo
    echo "Release summary:"
    echo "  Repository:  $repo"
    echo "  Tag:         $tag"
    echo "  Target:      $target"
    echo "  Title:       $title"
    if [[ $prerelease == 1 ]]; then
        echo "  Pre-release: yes"
    else
        echo "  Pre-release: no"
    fi
    if [[ -n $notes ]]; then
        echo "  Notes:       $notes"
    else
        echo "  Notes:       (GitHub-generated)"
    fi
    if [[ -n $asset ]]; then
        echo "  Asset:       $asset"
    else
        echo "  Asset:       (none)"
    fi
}

build_command() {
    local repo=$1 tag=$2 target=$3 title=$4 notes=$5 prerelease=$6 asset=$7
    CMD=(gh release create "$tag" --repo "$repo" --target "$target" --title "$title")
    if [[ $prerelease == 1 ]]; then
        CMD+=(--prerelease)
    fi
    if [[ -n $notes ]]; then
        CMD+=(--notes "$notes")
    else
        CMD+=(--generate-notes)
    fi
    if [[ -n $asset ]]; then
        CMD+=("$asset")
    fi
}

print_command() {
    build_command "$@"
    printf 'Command:'
    printf ' %q' "${CMD[@]}"
    printf '\n'
}

run_publish() {
    build_command "$@"
    "${CMD[@]}"
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
    main "$@"
fi
