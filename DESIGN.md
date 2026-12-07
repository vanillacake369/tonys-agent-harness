# Harness 구조 개편 명세

기준 리비전 `339152f` (`v0.0.5`). 아래 TO-BE와 파일 변경표는 구현 명세다.

## TL;DR

- **구조 목표 11 → 4.** 제품 디렉터리를 `cli/`, `core/`, `provider/`, `ops/`로 정리한다. 명령 등록은 `cli`, 배포 조율은 `core`, 설정 어댑터는 `provider`, 검증·빌드·설치는 `ops`가 맡는다.
- **모든 Provider에 같은 설정 적용 계약을 사용한다.** Claude·Codex·Kiro 모두 설정 조각 생성, 대상별 승인, 미리보기, 충돌 확인, 병합·백업, 재시도와 인수 테스트를 거친다. 설정 키와 형식은 각 Provider가 지원하는 네이티브 계약을 따르며, 새 Provider에도 같은 완료 기준을 적용한다.
- **상태줄은 Provider의 설정으로 전달한다.** Claude는 인라인 `statusLine`, Codex와 Kiro는 지원하는 네이티브 설정을 사용한다. 새 릴리스는 `harness` 실행 파일 하나를 배포한다. [Claude 상태줄](https://code.claude.com/docs/en/statusline#manually-configure-a-status-line) · [Codex 설정 참조](https://learn.chatgpt.com/docs/config-file/config-reference) · [Kiro 표시 설정](https://kiro.dev/docs/cli/chat/settings/#settings-display)
- **팀 Capability 원본은 Vault에 둔다.** Nix 구조 측정은 여러 언어의 복잡도를 다루는 기존 `tool-time-space-complexity-ljh`에 합친다. [Vault 사용 흐름](README.md#L27-L54)

## AS-IS 트리

기준 리비전의 최상위 제품 디렉터리 11개와 관련 파일이다. `…`는 트리에서 생략한 파일이다.

```text
.
├── .github/workflows/        check.yml, release.yml
├── claude-statusline/        main.go, command_test.go
├── cli/                     command-root.go, output-status.go, …
├── config/                  command-author.go, command-lifecycle.go, command-setup.go
├── contract/                git-evidence*.json, local-access.json, approval.md, evidence.md
├── core/
│   ├── config-reconcile.go
│   ├── provider-claude.go, provider-claude_test.go
│   ├── provider-outport.go, provider-outport-write.go, provider-outport_test.go
│   ├── provider-renderer.go, provider-renderer_test.go
│   └── environment-public.txt, runtime-generation.go, source-reconcile.go, …
├── dev/                     build-release.sh, check-all.sh, environment-run.sh, …
├── provider/                adapter-config.nix, provider-catalog.json, command-provider*.go, …
├── skill/                   공개 추적 Skill 3개, 파일 9개
├── source/                  command-source.go, command-source_test.go
│                            registry-sources.json은 로컬 Git 제외 파일
├── statusline/              claude-render.go, claude-render_test.go
├── tests/fixtures/           review/, skill-layout/
└── main.go, flake.nix, install.sh, justfile, Taskfile.yml, README.md, …
```

### AS-IS 컴포넌트

화살표는 실행 시 호출이나 설정·자산 전달을 나타낸다.

```mermaid
flowchart TD
    Entry["main.go"] --> CLI["Cobra 명령 조립 · cli, config, source, provider"]
    CLI --> Core["core · 검증과 배포"]
    Core --> State["Vault · Runtime · 승인된 Provider 링크"]
    Core --> ClaudeCore["core 내부 · Claude 설정 계산과 쓰기"]
    Build["Nix·릴리스 빌드"] --> Package["harness + 해시로 연결된 Go 렌더러"]
    Package -->|렌더러 제공| ClaudeCore
    ClaudeCore -->|설치| Renderer["Claude 프로필의 렌더러 파일"]
    ClaudeCore -->|명령 경로 기록| Settings["Claude settings.json"]
    Settings -->|설정 전달| Claude["Claude Code"]
    Claude -->|실행| Renderer
    Catalog["공개 Provider 카탈로그"] --> Nix["Nix 어댑터"]
    Catalog -->|환경설정 선언| ClaudeCore
    Nix --> Fragments["Claude 설정·MCP JSON / Codex TOML / Kiro MCP JSON"]
```

`main.go`가 분산된 명령을 조립하고 각 명령이 `core`를 호출한다. Go `apply`의 네이티브 설정 쓰기 단계는 Claude만 대상으로 삼는다. Claude 프로필에 렌더러를 설치하고 실행 경로를 기록한다. Codex·Kiro는 Nix 설정 조각을 제공하며 Home Manager가 명시적으로 설정된 `configSource` 링크를 관리할 수 있다. [명령 조립](https://github.com/vanillacake369/tonys-agent-harness/blob/339152ffb4de1c480d8f6389df1b13cbc1f0a2f8/main.go#L15-L25) · [렌더러 패키징](https://github.com/vanillacake369/tonys-agent-harness/blob/339152ffb4de1c480d8f6389df1b13cbc1f0a2f8/flake.nix#L64-L80) · [현재 적용 경로](https://github.com/vanillacake369/tonys-agent-harness/blob/339152ffb4de1c480d8f6389df1b13cbc1f0a2f8/core/config-reconcile.go#L406-L454) · [Home Manager 링크](provider/module-home-manager.nix#L8-L42)

## TO-BE 트리

최상위 제품 디렉터리 목표는 4개다. 새 파일 이름은 구현 기준이며, 전환용 구 경로는 마이그레이션 단계에서 정리한다.

```text
.
├── .github/workflows/        check.yml, release.yml
├── cli/
│   ├── command-root.go, command-completion.go
│   ├── command-setup.go, command-lifecycle.go, command-author.go
│   ├── command-source.go, command-provider.go
│   └── 관련 *_test.go, output-status.go, version.txt, …
├── core/
│   ├── provider-native.go, provider-native_test.go, provider-approval.go
│   ├── provider-settings-write.go, provider-ownership.go
│   ├── provider-link.go, provider-plan.go
│   ├── config-reconcile.go, deployment-plan.go, deployment-apply.go, deployment-report.go
│   ├── runtime-generation.go, source-reconcile.go, vault-crypto.go, …
│   ├── git-evidence.json, git-evidence.schema.json, tool-access.json
│   ├── testdata/            review/, skill-layout/
│   └── environment-public.txt, …
├── provider/
│   ├── claude-settings.go, claude-settings_test.go
│   ├── claude-profile.go, claude-profile_test.go
│   ├── codex-config.go, codex-config_test.go
│   ├── kiro-config.go, kiro-config_test.go
│   ├── claude-settings-defaults.json, settings-{catalog,json,mcp}.go
│   └── provider-catalog.json, adapter-config.nix, adapter-config_test.go, module-home-manager.nix
├── ops/                     환경 검사, 검증, 운영 진입점, 빌드·설치와 대응 테스트
└── main.go, flake.nix, install.sh, justfile, README.md, DESIGN.md, …
```

### TO-BE 컴포넌트

```mermaid
flowchart TD
    Entry["main.go · 어댑터 주입"] --> CLI["cli · Cobra 명령 등록"]
    CLI --> Core["core · 승인, 검증, 배포 순서"]
    Core --> State["Vault · Runtime · 승인된 Provider 링크"]
    Entry -->|구현 조립| Adapter["provider · Claude / Codex / Kiro 설정 어댑터"]
    Core -->|Plan / Apply 계약 호출| Adapter
    Config["공개 Provider 카탈로그 + 네이티브 기본값"] --> Adapter
    Config --> Nix["provider · Nix 설정 조각 생성"]
    Nix --> Fragments["Provider별 설정·MCP 조각"]
    Adapter -->|승인된 키만 병합| Claude["Claude · settings.json, 프로젝트 .mcp.json"]
    Adapter -->|승인된 키만 병합| Codex["Codex · config.toml"]
    Adapter -->|승인된 키만 병합| Kiro["Kiro · cli.json, mcp.json"]
    Ops["ops · 검증과 패키징"] --> Package["플랫폼별 harness 실행 파일 하나"]
```

Go import는 `main → cli, core, provider`, `cli → core`, `provider → core` 방향이다. `provider`가 참조하는 설정 계획·결과 타입은 `core/provider-native.go`에 둔다. 다이어그램의 `core → provider` 화살표는 주입된 구현에 대한 호출을 나타낸다. Core는 카탈로그에 등록된 Provider를 같은 경로로 처리하고, Go 적용과 Nix 조각 생성은 공통 선언을 각자 읽는다.

| 책임 | AS-IS | TO-BE |
|---|---|---|
| 명령 등록 | `main`, `cli`, `config`, `source`, `provider`에 분산 | `main`에서 구현을 조립하고 `cli`에서 Cobra 명령 등록 |
| 배포 순서 | `core/config-reconcile.go`에서 전체 순서와 Claude 구현을 연결 | `core`가 같은 계약으로 모든 Provider의 설정을 계획·적용·보고 |
| 네이티브 설정 | Claude는 Go 적용, Codex·Kiro는 설정 조각과 opt-in 링크 | 세 Provider 모두 조각 생성과 승인된 설정 병합을 지원. 파일 형식과 키는 각 어댑터가 해석 |
| 공개 설정과 개인 원본 | 설정 자산·계약·일부 Skill 사본이 여러 경로에 분산 | 공개 설정은 `provider`, 기계 계약과 합성 fixture는 `core`, 개인 Skill 원본은 Vault에 배치 |
| 검증과 릴리스 | `dev`, `justfile`, `Taskfile.yml`과 렌더러 동봉 패키지 | `ops`와 `just` 진입점, 단일 실행 파일 패키지 |

## 공통 Provider 설정 계약

1. **등록과 승인.** 카탈로그에는 Provider마다 이름, 네이티브 파일 형식, 설정 종류, 관리 가능한 키를 선언한다. `setup`은 같은 승인 흐름으로 Provider·대상 경로·관리 범위를 표시한다. Skill 링크 승인과 설정 파일 쓰기 승인은 별도로 기록한다. MCP 설정의 추가·변경도 해당 대상의 명시적 승인에 포함한다. 연결, OAuth, 도구 자동 승인은 기존 사용자 권한에서 결정한다.
2. **계획.** `Plan`은 승인된 대상의 현재 파일과 선언을 읽어 조각, 관리 키 변경 목록, 충돌과 적용 가능 여부를 반환한다. 모든 승인 대상의 사전 검증을 마친 뒤 Vault 커밋을 시작한다. `apply --dry-run`은 설정 파일·소유권 표시·백업을 생성하거나 변경하지 않는다. 결과에는 경로·키·판정만 남기고 설정 값과 자격증명은 출력하지 않는다.
3. **적용.** Core가 Vault → Runtime → Provider 링크 → 네이티브 설정 순서로 진행한다. 어댑터는 각 대상의 잠금 아래 승인 범위·소유권·원본 변경 여부를 재확인한 뒤 백업과 원자적 교체를 수행한다. 관리 키의 의미가 같으면 파일 바이트를 그대로 둔다. 편집이 필요하면 비관리 키·주석·기존 형식을 가능한 한 보존하고, 안전하게 병합할 수 없는 형식은 충돌로 보고한다. Home Manager 등 기존 관리자가 소유한 경로에서 쓰기 충돌을 감지한다. 파일별 관리 주체는 한 곳이다.
   MCP 주소 변경은 다시 승인하고, 파일 속 엔트리가 Harness가 기록한 이전 엔트리와 일치할 때 반영한다.
   사용자가 자격증명이나 권한을 추가한 엔트리는 충돌로 보존한다.
4. **결과와 재시도.** `provider_settings`는 Provider와 대상별 결과를 안정된 순서로 제공한다. 같은 입력 유형은 같은 상태를 받는다. 변경 예정은 `PLANNED`, 반영 완료는 `APPLIED`, 변경 없음은 `UP_TO_DATE`로 표시한다. 승인 없음·명시적 생략은 `SKIPPED`와 각각의 사유, 관리 충돌은 `BLOCKED`, 실행 실패는 `INCOMPLETE`, 앞 단계 실패로 미실행된 대상은 `DEFERRED`로 구분한다. 부분 실패의 `phase_results`에는 Vault·Runtime·Provider 링크 단계와 실패 지점을, 설정 행의 `written`에는 파일 교체 여부를 기록한다.
   재시도 시 성공한 대상은 `UP_TO_DATE`로 수렴한다. 파일 교체 도중 중단된 경우 후보 지문이 일치할 때 관리 기록을 복원한다.
   중단 사이에 다른 편집이 있어 기록을 검증할 수 없으면 대상 파일을 보존하고 충돌을 보고한다.
5. **완료 기준.** Claude·Codex·Kiro에 공통 계약 테스트를 전부 적용한다. 신규 Provider도 같은 테스트에 등록한다. 필수 케이스는 조각 일치, 승인 여부, 미리보기 무변경, 비관리 키 보존, 소유권 충돌, 실패 후 재시도, 두 번째 적용 무변경이다. 공급자 전용 기능은 지원 버전과 실제 클라이언트가 읽는 설정으로 따로 확인한다.

### Provider별 네이티브 설정

동등성의 기준은 세 Provider 모두 설정 파일에서 표시 옵션을 관리하고 실제 반영을 검증하는 것이다. 표시 항목은 각 클라이언트가 지원하는 모델·작업 경로·컨텍스트·사용량 등의 지표를 그대로 사용한다.

| Provider | 설정 대상 | 상태줄 처리와 인수 기준 |
|---|---|---|
| Claude | 승인된 프로필 `settings.json`. MCP는 별도로 승인된 프로젝트의 `.mcp.json` | `statusLine` 인라인 명령으로 출력하고 구 Harness 콜백을 전환한다. [상태줄](https://code.claude.com/docs/en/statusline#manually-configure-a-status-line) · [MCP 프로젝트 범위](https://code.claude.com/docs/en/mcp#project-scope) |
| Codex | 승인된 `config.toml`의 환경설정과 `mcp_servers` | `[tui]`의 `status_line`으로 해당 릴리스가 지원하는 표시 항목을 선언한다. 기존 TOML 주석·비관리 키를 보존하고 실제 Codex TUI에서 적용을 확인한다. [설정 파일](https://learn.chatgpt.com/docs/config-file/config-basic) · [설정 참조](https://learn.chatgpt.com/docs/config-file/config-reference) |
| Kiro | 승인된 `cli.json` 환경설정과 별도 `mcp.json` | 네이티브 Status line이 제공하는 표시 항목을 사용한다. Kiro CLI 3.6.2에서 `chat.statusLine.tui`, `chat.statusLine.lite`를 최상위 JSON 키로 읽는다. 각 객체의 `usage`와 `credits`를 활성화한다. 실제 터미널 표시 확인은 로그인된 합성 프로필의 인수 항목이다. [표시 설정](https://kiro.dev/docs/cli/chat/settings/#settings-display) · [CLI 설정 파일](https://kiro.dev/docs/cli/reference/settings/) · [MCP 설정 파일](https://kiro.dev/docs/mcp/configuration/) |

### Claude 전환 규칙

1. `provider/claude-settings-defaults.json`에 검토된 `statusLine` 객체를 선언한다. Nix의 `claude-settings-fragment`와 Go 어댑터가 이 설정을 같은 원본에서 읽는다. 기존 카탈로그는 나머지 Claude 환경설정을 선언한다. Go는 패키징된 기본값으로 관리할 명령을 고정하고, 일반 카탈로그의 임의 `statusLine.command`는 거부한다.
2. Claude Code가 `type: "command"`의 인라인 명령을 실행하고 세션 JSON을 표준 입력으로 전달한다. Harness의 산출물은 설정 파일이다. 기본 표시안은 모델명, 현재 디렉터리 이름, 컨텍스트 사용률을 한 줄에 출력한다. `jq`를 찾을 수 없거나 유효한 입력을 읽지 못하면 `Claude`를 표시한다. 누락된 사용률은 `--`로 표시하고, 세션 입력은 출력 데이터로만 다룬다. 이전 렌더러의 Git 조회와 추가 세션 지표는 이 기본 표시안에서 제거한다. Vim 모드는 Claude의 기본 표시를 사용한다. [Claude Code 상태줄 계약](https://code.claude.com/docs/en/statusline#manually-configure-a-status-line)
3. 명시적으로 승인된 기존 콜백이나 현재 Harness 소유로 검증된 해시 경로를 전환 대상으로 취급한다. 사용자 상태줄 또는 소유권을 입증할 수 없는 콜백은 충돌로 보고하고 보존한다. [현재 소유권과 콜백 판정](https://github.com/vanillacake369/tonys-agent-harness/blob/339152ffb4de1c480d8f6389df1b13cbc1f0a2f8/core/provider-outport.go#L64-L122) · [현재 해시 경로 판정](https://github.com/vanillacake369/tonys-agent-harness/blob/339152ffb4de1c480d8f6389df1b13cbc1f0a2f8/core/provider-outport.go#L149-L189)
4. 이전 관리 상태줄은 `settings.json`을 백업한 뒤 인라인 명령으로 교체한다. Harness가 소유한 해시 경로를 전환할 때만 `hideVimModeIndicator: true`를 정리해 기본 Vim 표시를 복원한다. 명시적으로 승인된 구 콜백은 명령과 타입만 적용하며 `padding` 등 나머지 설정은 보존한다. 구 버전의 소유권 마커와 실행 자산을 유지하고 새 상태는 별도 마커에 기록해, 백업한 설정 파일로 롤백할 수 있게 한다. 전환 뒤 구 자산을 회수할 때는 대상 소유권과 남은 참조를 확인한다. [Claude Code 설정 우선순위](https://code.claude.com/docs/en/settings#settings-precedence)

## 파일 변경표

| 변경 | AS-IS → TO-BE | 구현 근거와 확인 항목 |
|---|---|---|
| 삭제 | `claude-statusline/{main.go,command_test.go}`, `statusline/{claude-render.go,claude-render_test.go}` | 기본 설정에서 생성되는 명령과 합성 stdin 출력을 검증한 뒤 Go 실행 파일과 테스트를 제거한다. |
| 삭제·이관 | `core/provider-renderer.go`, `core/provider-renderer_test.go` | SHA-256 바인딩·플랫폼 검사·패키지 로딩을 제거한다. 프로필 경로 안전 검사는 Claude 프로필 구현으로 옮기고 구 콜백의 소유권 검증은 전환 코드에서 수행한다. |
| 분리·이동 | `core/provider-claude.go`, `core/provider-claude_test.go` → `provider/claude-settings*.go`, `provider/claude-profile*.go` | 카탈로그 해석·설정 병합·벤치마크와 프로필 잠금·원본 비교·백업을 각각의 코드 옆에 둔다. |
| 분리·이동 | `core/provider-outport.go`, `core/provider-outport-write.go` → `provider/claude-profile.go`와 `core/provider-native.go` | 렌더러 설치 단계를 없애고 공통 `Plan`·`Apply` 경계를 만든다. `core/provider-outport_test.go`의 시나리오를 공통 계약과 Claude 전환 회귀 테스트로 나눈다. |
| 추가 | `provider/codex-config.go`, `provider/kiro-config.go`와 대응 테스트, `core/provider-native_test.go` | TOML·JSON 어댑터를 같은 계약에 등록하고 Claude·Codex·Kiro의 공통 인수 케이스를 실행한다. |
| 추가·수정 | `provider/claude-settings-defaults.json`, `provider/provider-catalog.json`, `provider/adapter-config.nix`, `provider/adapter-config_test.go` | Provider별 네이티브 키와 설정 조각을 선언한다. 세 Provider에서 Nix 조각과 Go 적용 후보의 관리 키를 대조한다. |
| 수정 | `core/setup-config.go`, 이동 후 `cli/command-setup.go`, `README.md` | 모든 Provider의 설정 종류·대상을 같은 방식으로 승인한다. 구 `--claude-legacy-harness`는 정확한 기존 콜백 확인 용도로 전환 기간에 지원한다. |
| 분리·수정 | `core/config-reconcile.go`, `core/config-reconcile_test.go`, `main.go` | 계획·적용·보고를 분리하고 전체 Provider 어댑터를 조립한다. 렌더러 전용 상태와 경로를 제거하고 Provider·대상별 `provider_settings`와 부분 실패를 검증한다. |
| 이동 | `source/command-source*.go`, `config/command-*.go`, `provider/command-provider*.go` → `cli/` | Cobra 등록·입력·출력은 CLI에 모으고 Source 상태와 Provider 링크 관리는 Core에 둔다. |
| 이동·삭제 | `contract/git-evidence*.json` → `core/`의 내장 검증 자산, `contract/local-access.json` → `core/tool-access.json`, `contract/{approval,evidence}.md` 삭제 | `core/capability-validate.go`, `core/runtime-generation.go`, `core/validation-assets.go`와 관련 fixture를 갱신한다. 계약과 기존 실행 메타데이터를 대조한다. |
| 이동 | `tests/fixtures/{review,skill-layout}/` → `core/testdata/` | Go와 셸 검증 경로를 함께 바꾼다. 레거시 DAG 스키마 fixture도 호환성 검증에 사용한다. |
| 이동·삭제 | `dev/` → `ops/`, `Taskfile.yml` 제거 | `justfile`로 검증·프로파일링 진입점을 통합한다. `ops/eval-routing.py`는 과거 단발성 실험으로 제거한다. `worktree-create.sh` 제거는 외부 호출 확인 후 결정한다. |
| 수정 | `flake.nix`, `dev/build-release.sh` → `ops/build-release.sh`, `install.sh`, `dev/install-release_test.sh` → `ops/install-release_test.sh` | 새 아카이브는 플랫폼별 `harness` 실행 파일 1개를 제공한다. 과거 태그 설치를 지원하는 동안 기존 패키지의 자산 검증은 호환 경로에서 수행한다. |
| 수정 | `.github/workflows/{check,release}.yml`, `core/environment-public.txt`, `dev/{environment-run,check-all,check-boundary}.sh` → `ops/`, 아키텍처·릴리스 테스트 | 공개 입력 목록, 패키지 목록, 경로 허용 규칙을 함께 갱신한다. 키, Vault, 로컬 Source registry와 심볼릭 링크의 Nix 유입 차단을 확인한다. `core/environment-public.txt`는 checkout 식별에도 사용한다. |
| 이관·삭제 | 공개 `skill/` → 개인 Vault | 두 Skill의 5개 파일은 Vault 편집본과 일치한다. Nix 측정은 기존 `tool-time-space-complexity-ljh`에 통합하고 `tonys-nix`의 동일한 결과를 확인한 뒤 공개 Skill 경로를 제거한다. |
| 전환·삭제 | 체크아웃 `result` → 설치 디렉터리 `.harness-package` | `just install`이 패키지 GC root를 설치 경로에서 관리한다. `just setup`과 `just verify`는 체크아웃에 빌드 링크를 만들지 않는다. |
| 전환 | 로컬 `source/registry-sources.json` → Git 제외 `.harness-sources.json` | 기존 checkout 범위와 Source pin을 보존한다. 새 바이너리는 구 경로를 읽을 수 있어야 한다. 전환 시 두 파일이 다르면 오류로 보고 자동 병합을 막는다. |

## Phase · Milestone · Step

| Phase / Milestone | Steps | 검증 기준 |
|---|---|---|
| P1 / M1 공통 설정 적용과 상태줄 | S1. 대상별 승인·`Plan`·`Apply`·결과 계약을 고정한다. S2. Claude·Codex·Kiro 어댑터를 연결하고 네이티브 조각과 상태줄을 검증한다. S3. 구 Claude 프로필을 전환하고 Go 렌더러와 새 패키지의 부속 자산을 제거한다. | 공통 계약 테스트 3/3, 세 Provider의 Nix 조각과 Go 관리 키 일치, 합성 프로필에서 각 실제 클라이언트 표시 확인. Claude는 구 콜백 전환·미소유 콜백 보호·`jq` 미발견도 검증한다. |
| P2 / M2 Core·CLI·운영 구조 | S1. Cobra 명령을 `cli`로 이동한다. S2. Core 계획·쓰기·보고를 나누고 상태 전이 경계에 한국어 C-style 주석을 보강한다. S3. `ops`와 fixture를 이동하고 검증 진입점을 통합한다. | CLI 플래그·종료 코드·JSON 계약 확인. 세 Provider 혼합 적용에서 사전 검증, Vault → Runtime → Provider 링크 → 네이티브 설정 순서, 부분 실패 후 대상별 재시도 확인. `just verify`, 설치 테스트, 4종 아카이브 체크섬을 확인한다. |
| P3 / M3 공개·개인 경계 | S1. 새 바이너리의 계약과 Source registry 구 경로 호환을 검증한다. S2. 언어별 복잡도 Tool을 Vault에 적용하고 Runtime을 검증한다. S3. 새 설치에서 `apply --dry-run`을 확인한 뒤 공개 Skill, 구 계약과 빌드 링크를 제거한다. | 미리보기에 예상한 Tool 변경만 나타나고, 적용 뒤 Claude·Codex·Kiro에서 동일한 스크립트를 볼 수 있다. 3개 Source pin과 승인된 Provider 링크를 유지하며 새 설치에서 미리보기가 무변경으로 수렴한다. |

테스트부터 기준선을 고정한다. Core 주석은 잠금 범위, 검증 순서, 실패 시 보존 상태를 설명하는 `/* ... */` 블록으로 작성한다. `go:embed`와 빌드 지시문에는 Go 문법을 적용한다. [저장소 구현 규칙](AGENTS.md#L3-L25)

이전 바이너리로 되돌릴 때는 해당 시점의 체크아웃에서 실행한다. 이전 버전은 `contract/`와 `source/registry-sources.json`을 직접 읽는다. 프로필 설정도 되돌리는 경우 해당 시점의 설정 백업과 부속 자산을 함께 사용한다. [이전 계약 경로](https://github.com/vanillacake369/tonys-agent-harness/blob/339152ffb4de1c480d8f6389df1b13cbc1f0a2f8/core/capability-validate.go#L118-L125) · [이전 Source registry 경로](https://github.com/vanillacake369/tonys-agent-harness/blob/339152ffb4de1c480d8f6389df1b13cbc1f0a2f8/core/source-reconcile.go#L49-L59)

## 구현 및 인수 상태

| 단계 | 관측 결과 |
|---|---|
| P1 | Claude·Codex·Kiro의 공통 승인·미리보기·적용·재적용과 Nix 조각 일치 3/3. 세 Provider의 MCP 주소 재승인, 외부 설정 소유권 충돌, 원본 변경 감지와 부분 실패 재시도를 합성 프로필에서 검증했다. |
| P2 | Cobra 명령을 `cli/`에, 배포의 계획·적용·보고를 `core/`에, 운영 진입점을 `ops/`에 배치했다. 4개 플랫폼 아카이브의 실행 파일과 체크섬, 구 패키지 설치 호환성을 검증했다. |
| P3 | 계약 3개를 내장했다. 실제 Vault에 `tool-time-space-complexity-ljh` 한 건을 갱신한 뒤 세 Provider에서 동일한 스크립트를 확인했다. 적용 전후 그래프는 107 노드·102 간선이며, Source registry와 Provider 설정 파일의 해시가 일치했다. 공개 Skill, 구 계약과 체크아웃 빌드 링크를 제거했다. |

현재 Git 추적 제품 최상위 디렉터리는 `cli/`, `core/`, `provider/`, `ops/` 네 곳이다.
`source/registry-sources.json`이 남아 있는 체크아웃은 이전 로컬 파일을 읽으며, 두 경로의 내용이
다르면 쓰기 없이 실패한다.

| 실제 클라이언트 | 격리 환경에서 관측한 결과 |
|---|---|
| Claude Code 2.1.326 | 생성된 `settings.json`으로 실제 TUI 상태줄을 표시했다. 합성 stdin에서 컨텍스트 35%와 잘못된 입력·`jq` 미설치 시 대체 출력도 확인했다. |
| Codex 0.169.0 | 실제 TUI에 모델·작업 경로·컨텍스트가 표시됐다. 모델 요청 없이 합성 Provider로 시작했다. |
| Kiro CLI 3.6.2 | CLI가 생성된 `.tui`와 `.lite` 설정 두 객체를 읽었다. 터미널은 로그인 단계에 멈춰 상태줄 표시는 인수 보류다. |

### 복잡도 Tool과 설치 전환 검증

| 경로 | 검증 결과 |
|---|---|
| `skill/` | Go와 Python은 Lizard에서 함수별 CCN을 출력했다. Nix 파서로 `tonys-nix`의 `9b1350c`와 `670b534`를 비교했으며 보고서가 기존 측정기와 일치했다. `flake.nix lib modules` 범위에서 45 → 44개 파일, 구조적 결정 수 56 → 53, 최대 `if` 깊이 8 → 8이었다. |
| `contract/` | 새 바이너리로 설치를 교체했다. 이전 JSON 없이 합성 계약과 기존 Vault의 미리보기를 확인했다. |
| `result` | 설치 디렉터리의 `.harness-package`가 Nix GC root로 등록됐다. 로컬 재설치, 패키지 다운로드 설치 전환, 기존 실행 파일 보존과 체크아웃 링크 미생성을 테스트했다. |

### 성능 비교

기준은 `v0.0.5`이며 Apple M4에서 합성 Vault와 Provider 링크 승인 3개를 사용했다.
각 입력은 1회 워밍업 뒤 7회 교차 실행했다. 표는 중앙값이다.

| 합성 Skill 수 | 기존 apply | 변경 apply | 기존 dry-run | 변경 dry-run |
|---:|---:|---:|---:|---:|
| 8 | 186.43 ms | 186.97 ms (+0.3%) | 186.48 ms | 185.78 ms (−0.4%) |
| 86 | 1329.58 ms | 1373.95 ms (+3.3%) | 1344.59 ms | 1303.28 ms (−3.1%) |

네이티브 설정 파일은 별도 미세 벤치마크에서 측정했다. 1 MiB Claude 설정의 무변경 병합은
기존 약 1.22 ms에서 약 0.44 ms로, 메모리 할당은 약 1.06 MB에서 약 571 B로 줄었다.
