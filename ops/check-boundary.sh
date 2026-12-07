#!/usr/bin/env bash
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd -P)
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
fixture=$(cd "$fixture" && pwd -P)
repo="$fixture/repo"
mkdir -p "$repo" "$fixture/bin"
while IFS= read -r name; do
  mkdir -p "$repo/$(dirname "$name")"
  cp "$root/$name" "$repo/$name"
done < "$root/core/environment-public.txt"
mkdir -p "$repo/capability" "$repo/.private" "$repo/source"
printf 'synthetic secret\n' > "$repo/capability/secret.md"
printf 'synthetic secret\n' > "$repo/capability.enc"
printf 'synthetic secret\n' > "$repo/.private/key"
printf 'synthetic private registry\n' > "$repo/.harness-sources.json"
printf 'synthetic private registry\n' > "$repo/source/registry-sources.json"
cat > "$fixture/bin/nix" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
touch "$BOUNDARY_NIX_INVOKED"
[[ $2 == --no-update-lock-file ]]
public=$PWD
[[ "$public" != "$BOUNDARY_SOURCE_REPO" && "$public" != "$BOUNDARY_SOURCE_REPO/"* ]]
[[ -f "$public/main.go" && -f "$public/core/environment-public.txt" ]]
[[ ! -e "$public/capability" && ! -e "$public/capability.enc" && ! -e "$public/.private" ]]
[[ ! -e "$public/.harness-sources.json" && ! -e "$public/source/registry-sources.json" ]]
case "$1" in
build)
  [[ $3 == --out-link && $4 == "$BOUNDARY_PACKAGE" && $5 == "path:$public" ]]
  ;;
develop)
  [[ $3 == "path:$public" && $4 == -c && $5 == bash && $6 == ops/build-release.sh ]]
  [[ -f LICENSE && -f README.md && -f install.sh ]]
  mkdir dist
  touch dist/checksums.txt
  ;;
*) exit 2 ;;
esac
SH
chmod +x "$fixture/bin/nix"
export PATH="$fixture/bin:$PATH" BOUNDARY_NIX_INVOKED="$fixture/nix-invoked" BOUNDARY_SOURCE_REPO="$repo"
export BOUNDARY_PACKAGE="$fixture/installation/.harness-package"
bash "$repo/ops/environment-run.sh" build "$BOUNDARY_PACKAGE"
bash "$repo/ops/environment-run.sh" release
[[ -f "$repo/dist/checksums.txt" && -f "$repo/dist/install.sh" ]]
rm "$BOUNDARY_NIX_INVOKED"
cp "$repo/core/environment-public.txt" "$fixture/manifest"
for name in .harness-sources.json source/registry-sources.json capability.enc .private/key; do
  cp "$fixture/manifest" "$repo/core/environment-public.txt"
  printf '%s\n' "$name" >> "$repo/core/environment-public.txt"
  if bash "$repo/ops/environment-run.sh" build "$BOUNDARY_PACKAGE" || [[ -e "$BOUNDARY_NIX_INVOKED" ]]; then
    echo "FAIL: private manifest entry was accepted: $name" >&2
    exit 1
  fi
done
cp "$fixture/manifest" "$repo/core/environment-public.txt"
rm "$repo/cli/command-source.go"
ln -s "$repo/capability.enc" "$repo/cli/command-source.go"
if bash "$repo/ops/environment-run.sh" build "$BOUNDARY_PACKAGE" || [[ -e "$BOUNDARY_NIX_INVOKED" ]]; then
  echo 'FAIL: public source symlink was accepted' >&2
  exit 1
fi
echo 'PUBLIC_BOUNDARY=PASS (mock Nix, no actual Nix execution)'
