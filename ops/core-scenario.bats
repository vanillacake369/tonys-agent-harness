#!/usr/bin/env bats

setup() {
  test_root=$(mktemp -d "${TMPDIR:-/tmp}/harness-core-bats.XXXXXX")
  test_root=$(cd "$test_root" && pwd -P)
  fixture="$test_root/fixture"
  scenario="$BATS_TEST_DIRNAME/core-scenario.sh"
  catalog="$BATS_TEST_DIRNAME/../provider/provider-catalog.json"
}

teardown() {
  rm -rf -- "$test_root"
}

@test "setup creates only a synthetic public fixture" {
  run bash "$scenario" setup "$fixture" "$catalog"
  [ "$status" -eq 0 ]
  [ -f "$fixture/repo/core/environment-public.txt" ]
  [ -f "$fixture/repo/provider/provider-catalog.json" ]
  [ ! -e "$fixture/state" ]
  [ ! -e "$fixture/vault" ]
  [ ! -e "$fixture/config" ]
}

@test "setup refuses to overwrite an existing target" {
  mkdir -p "$fixture"
  printf 'keep\n' >"$fixture/marker"
  run bash "$scenario" setup "$fixture" "$catalog"
  [ "$status" -eq 2 ]
  [ "$(cat "$fixture/marker")" = keep ]
}

@test "run executes the read-only core status scenario" {
  [ -n "${HARNESS_CORE_BIN:-}" ]
  run bash "$scenario" setup "$fixture" "$catalog"
  [ "$status" -eq 0 ]

  run bash "$scenario" run "$HARNESS_CORE_BIN" "$fixture"
  [ "$status" -eq 0 ]
  [[ "$output" == *"provider=codex status=DISABLED"* ]]
  [[ "$output" == *"Next: harness setup"* ]]
  [ ! -e "$fixture/state" ]
}

@test "just exposes the portable core gate and both profiling entry points" {
  run just --justfile "$BATS_TEST_DIRNAME/../justfile" --list
  [ "$status" -eq 0 ]
  grep -Eq '^[[:space:]]+core[[:space:]]' <<<"$output"
  grep -Eq '^[[:space:]]+core-perf[[:space:]]' <<<"$output"
  grep -Eq '^[[:space:]]+core-trace[[:space:]]' <<<"$output"
}

@test "verify builds through the check without leaving a checkout result link" {
  repo="$test_root/repo"
  mkdir -p "$repo/ops"
  cp "$BATS_TEST_DIRNAME/../justfile" "$repo/justfile"
  cat >"$repo/ops/environment-run.sh" <<'SH'
printf '%s\n' "$1" >> actions
if [[ "$1" == build ]]; then
  ln -s package result
fi
SH

  run just --justfile "$repo/justfile" --working-directory "$repo" verify
  [ "$status" -eq 0 ]
  [ "$(cat "$repo/actions")" = check ]
  [ ! -L "$repo/result" ]
}

@test "local install owns the package link outside the checkout and allows repeat installs" {
  repo="$test_root/repo"
  install_bin="$test_root/user bin"
  package="$test_root/package"
  mkdir -p "$repo/ops" "$package/bin" "$install_bin"
  cp "$BATS_TEST_DIRNAME/install-local.sh" "$repo/ops/"
  printf '#!/bin/sh\nprintf "candidate\\n"\n' >"$package/bin/harness"
  chmod 0755 "$package/bin/harness"
  printf 'old wrapper\n' >"$install_bin/harness"
  cat >"$repo/ops/environment-run.sh" <<'SH'
set -e
[[ "$1" == build && "$2" == "$MOCK_INSTALL_BIN/.harness-package" ]]
[[ "${MOCK_FAIL:-0}" == 0 ]]
ln -sfn "$MOCK_PACKAGE" "$2"
SH

  run env MOCK_INSTALL_BIN="$install_bin" MOCK_PACKAGE="$package" MOCK_FAIL=1 \
    sh "$repo/ops/install-local.sh" --bin-dir "$install_bin"
  [ "$status" -ne 0 ]
  [ "$(cat "$install_bin/harness")" = 'old wrapper' ]

  run env MOCK_INSTALL_BIN="$install_bin" MOCK_PACKAGE="$package" sh "$repo/ops/install-local.sh" --bin-dir "$install_bin"
  [ "$status" -eq 0 ]
  [ "$(readlink "$install_bin/harness")" = .harness-package/bin/harness ]
  [ ! -L "$repo/result" ]
  run "$install_bin/harness"
  [ "$status" -eq 0 ]
  [ "$output" = candidate ]

  run env MOCK_INSTALL_BIN="$install_bin" MOCK_PACKAGE="$package" sh "$repo/ops/install-local.sh" --bin-dir "$install_bin"
  [ "$status" -eq 0 ]
  rm "$install_bin/harness"
  ln -s "$package/bin/harness" "$install_bin/harness"
  run sh "$repo/ops/install-local.sh" --bin-dir "$install_bin"
  [ "$status" -ne 0 ]
  [ "$(readlink "$install_bin/harness")" = "$package/bin/harness" ]
}

@test "full gate scans Git history before public release" {
  run grep -F 'gitleaks dir --no-banner --redact --exit-code 1 .' "$BATS_TEST_DIRNAME/check-all.sh"
  [ "$status" -eq 0 ]
  run grep -F 'gitleaks git --no-banner --redact --exit-code 1 .' "$BATS_TEST_DIRNAME/check-all.sh"
  [ "$status" -eq 0 ]
}

@test "core gate evaluates Nix only from the public snapshot" {
  source_repo=$(cd "$BATS_TEST_DIRNAME/.." && pwd -P)
  mock_bin="$test_root/bin"
  mkdir -p "$mock_bin"
  cat >"$mock_bin/nix" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
[[ "$PWD" != "$HARNESS_SOURCE_REPO" && "$PWD" != "$HARNESS_SOURCE_REPO/"* ]]
[[ -f core/cli-blackbox_test.go ]]
[[ -f core/scenario-status.txtar ]]
[[ -f ops/core-scenario.sh ]]
case "$1" in
flake) [[ "$2" == check && "$3" == --no-update-lock-file && "$4" == "path:$PWD" ]] ;;
build)
  [[ "$#" -eq 8 && "$2" == --no-link && "$3" == --no-update-lock-file ]]
  [[ "$4" == "path:$PWD#claude-settings-fragment" && "$5" == "path:$PWD#claude-config-fragment" ]]
  [[ "$6" == "path:$PWD#codex-config-fragment" && "$7" == "path:$PWD#kiro-config-fragment" ]]
  [[ "$8" == "path:$PWD#kiro-settings-fragment" ]]
  : >"$HARNESS_FRAGMENT_PROBE"
  ;;
develop) [[ "$2" == --no-update-lock-file && "$3" == "path:$PWD" ]] ;;
*) exit 2 ;;
esac
SH
  chmod 0700 "$mock_bin/nix"

  run env HARNESS_SOURCE_REPO="$source_repo" PATH="$mock_bin:$PATH" \
    HARNESS_FRAGMENT_PROBE="$test_root/fragments-built" bash "$BATS_TEST_DIRNAME/environment-run.sh" core
  [ "$status" -eq 0 ]
  [ -f "$test_root/fragments-built" ]
}

@test "bootstrap recomputes the vendor hash instead of reusing a stale fixed output" {
  repo="$test_root/repo"
  mock_bin="$test_root/bin"
  mkdir -p "$repo" "$mock_bin"
  while IFS= read -r name; do
    mkdir -p "$repo/$(dirname "$name")"
    cp "$BATS_TEST_DIRNAME/../$name" "$repo/$name"
  done <"$BATS_TEST_DIRNAME/../core/environment-public.txt"

  cat >"$mock_bin/nix" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
case "$1 $2" in
"flake lock") exit 0 ;;
"build --no-link")
  if [[ ! -e "$MOCK_STATE" ]]; then
    grep -Fx 'sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=' ops/vendor-hash.txt
    : >"$MOCK_STATE"
    echo '       got:    sha256-BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=' >&2
    exit 1
  fi
  grep -Fx 'sha256-BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=' ops/vendor-hash.txt
  ;;
*) exit 2 ;;
esac
SH
  chmod 0700 "$mock_bin/nix"

  run env MOCK_STATE="$test_root/nix-build-count" PATH="$mock_bin:$PATH" \
    bash "$repo/ops/environment-run.sh" bootstrap
  [ "$status" -eq 0 ]
  grep -Fx 'sha256-BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=' "$repo/ops/vendor-hash.txt"
}

@test "profiling rejects non-Linux hosts before running tools" {
  # 호스트가 Darwin을 보고하도록 준비한다.
  mock_bin="$test_root/bin"
  mkdir -p "$mock_bin"
  cat >"$mock_bin/uname" <<'SH'
#!/bin/sh
printf 'Darwin\n'
SH
  chmod 0700 "$mock_bin/uname"

  # perf 시나리오를 요청한다.
  run env PATH="$mock_bin" "$BASH" "$BATS_TEST_DIRNAME/profile-core.sh" perf

  # 프로파일링 도구를 호출하기 전에 지원하지 않는 플랫폼을 거부한다.
  [ "$status" -eq 2 ]
  [ "$output" = 'BLOCKED: core profiling requires Linux' ]
}

@test "profiling reports a missing Linux tool without attempting the scenario" {
  # perf가 없는 Linux 호스트를 준비한다.
  mock_bin="$test_root/bin"
  mkdir -p "$mock_bin"
  cat >"$mock_bin/uname" <<'SH'
#!/bin/sh
printf 'Linux\n'
SH
  chmod 0700 "$mock_bin/uname"

  # perf 시나리오를 요청한다.
  run env PATH="$mock_bin" "$BASH" "$BATS_TEST_DIRNAME/profile-core.sh" perf

  # 프로파일링이 실행 파일의 부재를 보고한다.
  [ "$status" -eq 1 ]
  [ "$output" = 'BLOCKED: perf unavailable' ]
}

@test "trace rejects a successful probe that observed no core call" {
  # 관측한 호출이 없는 Linux 프로브가 성공 코드로 종료되도록 준비한다.
  mock_bin="$test_root/bin"
  mkdir -p "$mock_bin"
  cat >"$mock_bin/uname" <<'SH'
#!/bin/sh
printf 'Linux\n'
SH
  cat >"$mock_bin/bpftrace" <<'SH'
#!/bin/sh
printf '@calls: 0\n'
SH
  chmod 0700 "$mock_bin/uname" "$mock_bin/bpftrace"

  # 추적 시나리오를 요청한다.
  run env PATH="$mock_bin:$PATH" "$BASH" "$BATS_TEST_DIRNAME/profile-core.sh" trace

  # 프로파일링이 관측값 누락을 보고하고 실패한다.
  [ "$status" -eq 1 ]
  [[ "$output" == *'BLOCKED: core.readStatus call not observed'* ]]
}
