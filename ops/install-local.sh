#!/bin/sh
set -eu

fail() {
  printf 'harness local installer: %s\n' "$*" >&2
  exit 1
}

bin_dir="${HOME:?HOME is required}/.local/bin"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --bin-dir)
      [ "$#" -ge 2 ] && [ -n "$2" ] || fail '--bin-dir requires a directory'
      bin_dir=$2
      shift
      ;;
    *) fail 'usage: install-local.sh [--bin-dir DIR]' ;;
  esac
  shift
done

case "$bin_dir" in /*) ;; *) bin_dir="$PWD/$bin_dir" ;; esac
repo=$(cd "$(dirname "$0")/.." && pwd -P)
mkdir -p "$bin_dir"
bin_dir=$(cd "$bin_dir" && pwd -P)
destination="$bin_dir/harness"
package="$bin_dir/.harness-package"
target=.harness-package/bin/harness
if [ -L "$destination" ]; then
  [ "$(readlink "$destination")" = "$target" ] && [ ! -d "$destination" ] ||
    fail "unmanaged symlink at $destination"
elif [ -e "$destination" ] && [ ! -f "$destination" ]; then
  fail "unmanaged path at $destination"
fi
if [ -e "$package" ] && [ ! -L "$package" ]; then
  fail "unmanaged path at $package"
fi
if [ -L "$package" ] && [ ! -L "$destination" ]; then
  case "$(readlink "$package")" in
    /nix/store/*-tonys-agent-harness-*) ;;
    *) fail "unmanaged symlink at $package" ;;
  esac
fi

# 설치 경로가 직접 GC root를 소유한다. 체크아웃 이동 후에도 같은 패키지를 실행한다.
bash "$repo/ops/environment-run.sh" build "$package"
[ -x "$package/bin/harness" ] || fail "build did not produce an executable at $package/bin/harness"

staged=$(mktemp -d "$bin_dir/.harness.XXXXXXXX")
cleanup() {
  rm -f "$staged/harness"
  rmdir "$staged"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
ln -s "$target" "$staged/harness"
mv -f "$staged/harness" "$destination"
printf 'Installed current checkout at %s\n' "$destination"
case ":${PATH:-}:" in
  *":$bin_dir:"*) ;;
  *) printf 'Add %s to your PATH to run harness.\n' "$bin_dir" ;;
esac
