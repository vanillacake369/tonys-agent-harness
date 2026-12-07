default:
    @just --list --unsorted --list-submodules

# 공개 의존성을 검증하고 테스트한 뒤 실행 파일을 빌드한다.
setup:
    @bash ops/environment-run.sh bootstrap
    @bash ops/environment-run.sh check

# 공개 스냅샷에서 실행 파일을 빌드하고 저장소 전체를 검증한다.
verify:
    @bash ops/environment-run.sh check

# Core 단위·통합·Nix 시나리오와 성능 검사를 실행한다.
core:
    @bash ops/environment-run.sh core

# Linux perf로 Core 상태 조회 비용을 측정한다.
core-perf:
    @bash ops/environment-run.sh profile perf

# Linux bpftrace로 Core readStatus 호출 횟수를 확인한다.
core-trace:
    @bash ops/environment-run.sh profile trace

# 공개 스냅샷에서 플랫폼별 릴리스 파일을 빌드한다.
release:
    @bash ops/environment-run.sh release

# 현재 체크아웃을 빌드해 설치한다. 버전을 주면 GitHub Release에서 설치한다.
[positional-arguments]
install *args:
    @if [ "$#" -eq 0 ] || [ "$1" = "--bin-dir" ]; then sh ops/install-local.sh "$@"; else sh install.sh "$@"; fi

# 최신 또는 지정한 GitHub Release에서 Harness를 설치한다.
[positional-arguments]
install-release *args:
    @sh install.sh "$@"
