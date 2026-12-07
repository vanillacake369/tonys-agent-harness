#!/usr/bin/env bash
set -euo pipefail
umask 077

# 공개 allowlist만 Nix 입력으로 전달한다. 개인 checkout 전체를 전달하지 않는다.
repo=$(cd "$(dirname "$0")/.." && pwd -P)
cd "$repo"
action=${1:-check}
[[ $# -le 2 ]] || {
    echo 'usage: environment-run.sh bootstrap|build OUT_LINK|check|core|release|test [MODULE]|profile perf|trace' >&2
    exit 2
}
case "$action" in
bootstrap | check | core | release) [[ $# -le 1 ]] || exit 2 ;;
build) [[ $# -eq 2 && $2 == /* ]] || exit 2 ;;
test) ;;
profile) [[ $# -eq 2 && ($2 == perf || $2 == trace) ]] || exit 2 ;;
*)
    echo 'unknown development action' >&2
    exit 2
    ;;
esac
command -v nix >/dev/null || {
    echo 'BLOCKED: install Nix first' >&2
    exit 1
}
public=$(mktemp -d "${TMPDIR:-/tmp}/harness-public.XXXXXX")
trap 'rm -rf -- "$public"' EXIT
public=$(cd "$public" && pwd -P)
[[ "$public" != "$repo" && "$public" != "$repo/"* ]] || {
    echo 'unsafe temporary location' >&2
    exit 1
}
manifest=core/environment-public.txt
[[ -f "$manifest" && ! -L "$manifest" && ! -L core ]] || exit 1
while IFS= read -r file || [[ -n "$file" ]]; do
    [[ "$file" =~ ^[a-zA-Z0-9._/-]+$ && "$file" != /* && "$file" != *//* ]] || exit 1
    [[ "/$file/" != */../* && "/$file/" != */./* ]] || exit 1
    [[ "$file" != */*/* && "$file" != */.* ]] || exit 1
    case "$file" in
    flake.nix | flake.lock | go.mod | go.sum | main.go | LICENSE | README.md | install.sh) ;;
    core/*.go | core/*.sh | core/*.txtar | core/environment-public.txt | core/metadata-validate.py | \
        core/dag-contract.schema.json | core/git-evidence.json | core/git-evidence.schema.json | \
        core/tool-access.json) ;;
    cli/*.go | cli/version.txt | provider/*.go | provider/*.nix | provider/*.json | \
        ops/*.bats | ops/*.go | ops/*.sh | ops/vendor-hash.txt) ;;
    *)
        echo 'unapproved public path' >&2
        exit 1
        ;;
    esac
    parent=$(dirname "$file")
    [[ $(cd "$parent" && pwd -P) == "$repo/${parent#./}" || "$parent" == . ]] || exit 1
    [[ -f "$file" && ! -L "$file" && ! -e "$public/$file" ]] || exit 1
    [[ $(find "$file" -type f -links 1 -print) == "$file" ]] || exit 1
    mkdir -p "$public/$parent"
    cp -- "$file" "$public/$file"
done <"$manifest"
for file in "$manifest" flake.nix flake.lock; do [[ -f "$public/$file" ]] || exit 1; done
cd "$public"
if [[ $action == bootstrap ]]; then
    printf '%s\n' 'sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=' >ops/vendor-hash.txt
    nix flake lock "path:$public"
    if ! log=$(nix build --no-link --no-update-lock-file "path:$public" 2>&1); then
        hash=$(sed -nE 's/^[[:space:]]*got:[[:space:]]*(sha256-[A-Za-z0-9+/]{43}=)[[:space:]]*$/\1/p' <<<"$log")
        [[ "$hash" =~ ^sha256-[A-Za-z0-9+/]{43}=$ ]] || {
            printf '%s\n' "$log" >&2
            exit 1
        }
        printf '%s\n' "$hash" >ops/vendor-hash.txt
        nix build --no-link --no-update-lock-file "path:$public"
    fi
    cp flake.lock "$repo/flake.lock"
    cp ops/vendor-hash.txt "$repo/ops/vendor-hash.txt"
    echo 'Dependency lock and vendor hash verified.'
    exit
fi
if [[ $action == build ]]; then
    [[ ! -e "$2" || -L "$2" ]] || {
        echo 'unmanaged build output path' >&2
        exit 1
    }
    nix build --no-update-lock-file --out-link "$2" "path:$public"
    exit
fi
if [[ $action == release ]]; then
    if [[ -e "$repo/dist" || -L "$repo/dist" ]]; then
        echo 'BLOCKED: dist already exists' >&2
        exit 1
    fi
    nix develop --no-update-lock-file "path:$public" -c bash ops/build-release.sh
    cp install.sh dist/install.sh
    mkdir "$repo/dist"
    mv dist/* "$repo/dist/"
    exit
fi
if [[ $action == check || $action == core ]]; then
    nix flake check --no-update-lock-file "path:$public"
    nix build --no-link --no-update-lock-file \
        "path:$public#claude-settings-fragment" "path:$public#claude-config-fragment" \
        "path:$public#codex-config-fragment" "path:$public#kiro-config-fragment" \
        "path:$public#kiro-settings-fragment"
fi
nix develop --no-update-lock-file "path:$public" -c bash -c '
  cd "$1" || exit 1
  case "$2" in
    core) exec bash ops/check-core.sh ;;
    profile) exec bash ops/profile-core.sh "$3" ;;
    *) exec bash ops/check-all.sh "$2" "$3" ;;
  esac
' _ "$repo" "$action" "${2:-all}"
