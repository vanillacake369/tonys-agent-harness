# Tony's Agent Harness

검토된 **Tool, Skill, DAG, Agent 설정**을 암호화된 원본(Vault)에서 검증한 뒤, 각
AI Provider가 읽을 수 있는 런타임 환경으로 안전하게 배포하는 로컬 CLI
도구입니다.

> [!IMPORTANT]
>
> 이 도구는 에이전트의 판단이나 스킬 실행을 대신하지 않습니다.
> 설정의 규격과 계약만 선언하며, 실제 실행과 권한 집행은 각 AI Provider가
> 담당합니다. (Nix는 공개된 빌드·런타임 의존성만 제공합니다.)

## Why Harness?

여러 AI 도구(Codex, Claude 등)를 함께 쓰다 보면 도구마다 설정 위치와 형식이 달라
같은 구성을 반복해서 복사하게 됩니다. 이 과정에서 어떤 파일이 진짜 원본인지
파악하기 어려워집니다.

또한 AI 에 대한 설정을 그대로 버전 관리 시스템(GitHub,GitLab,,,) 에 배포하게되면
회사 혹은 숨겨야하는 코드를 활용하는 스킬과 설정들이 노출될 수 있습니다.

이를 해결하기 위해 본 Harness는
**단일 암호화 Vault**를 진실의 원천(Single Source of Truth)으로 삼아
다음 세 가지 영역을 엄격히 분리합니다.

- **`config` (설정 및 수명주기):** 암호화된 Vault, 로컬 편집용 Workspace, 검증
  후보, 배포된 Runtime 관리
- **`source` (외부 리소스):** 사전에 검토한 특정 Git 커밋에서 가져오는 외부
  Skill·Tool
- **`provider` (연결 경계):** 배포된 Runtime을 읽을 수 있도록 사용자가
  명시적으로 승인한 AI 도구 연결

보안을 위해 외부 Source 버전(pin) 변경이나 Provider 연결은
절대 자동으로 승인하지 않습니다.
또한 Vault 저장과 Runtime 활성화를 별도의 트랜잭션으로 처리하여,
부분 실패를 마치 하나의 완벽한 배포인 것처럼 포장하지 않습니다.

## Quick Start

### 사전 요구사항

- [Nix](https://nixos.org) 및 [just](https://github.com)
- Private Git 저장소를 외부 Source로 쓸 경우 [GitHub CLI (`gh`)](https://github.com) 인증 필요

### 1. 빌드 및 설치

```sh
just setup
export PATH="$PWD/result/bin:$PATH"

harness --version
harness status
```

> [!NOTE]
>
> **참고:** GitHub Release에서 Linux/macOS(amd64/arm64)용 단일 바이너리도 받을
> 수 있습니다. 단, 이 바이너리에는 `sops`, `age`, `git`, `gh` 및 검증용 셸
> 도구가 포함되어 있지 않으므로 시스템 `PATH`에 직접 설치해야 합니다. 재현
> 가능한 환경이 필요하면 위의 Nix 빌드를 권장합니다. _(v0 버전대는 아직 하위
> 호환성을 보장하지 않습니다.)_

#### GitHub Release 바이너리 설치

macOS/Linux의 amd64와 arm64를 지원합니다. [Releases](https://github.com/vanillacake369/tonys-agent-harness/releases)에서
`install.sh`가 포함된 태그를 골라 아래 예시의 태그를 바꾸세요. 다운로드에는
GitHub CLI(`gh`)가 필요합니다.

```sh
tag=v0.0.3
gh release download "$tag" --repo vanillacake369/tonys-agent-harness --pattern install.sh &&
  sh install.sh --version "$tag"
export PATH="$HOME/.local/bin:$PATH"
harness --version
```

설치 스크립트는 플랫폼별 아카이브의 SHA-256을 확인하고 기본 경로인
`~/.local/bin`에 `harness`를 설치합니다. `--bin-dir DIR`로 경로를 바꿀 수 있습니다.
checkout에서 `just install`을 실행하면 현재 checkout을 빌드해 설치합니다.
최신 GitHub Release를 설치하려면 `just install-release`, 특정 버전은
`just install v0.0.3`를 실행하세요. 설치 경로를 바꾸려면 `just install --bin-dir DIR`을
사용할 수 있습니다.

셸 자동완성은 `harness completion`으로 설치합니다. 기본값은 `$SHELL`이며,
`harness completion zsh`처럼 bash, zsh, fish 중 하나를 직접 선택할 수 있습니다.
새 셸을 열면 자동완성이 활성화됩니다.

### 2. 체크아웃 등록과 최초 설정

Harness 체크아웃에서 시작합니다.

```sh
harness setup
harness apply
```

대화형 `setup`에서 가져올 번들 디렉터리 또는 `empty`를 선택합니다. `empty`를 선택하면
Workspace에 유효한 Capability를 추가한 뒤 적용합니다. 사용할 Provider의 이름과 접근 범위를
확인하면 해당 Harness 상태에 승인을 기록합니다. 이후 `apply`가 후보를 검증하고 승인된
Provider의 링크를 동기화합니다. Provider는 해당 상태의 스킬 Runtime 전체를 읽을 수 있습니다.

`setup`으로 등록한 체크아웃은 다른 디렉터리에서도 사용할 수 있습니다. 명시적인 `--repo` 또는
`HARNESS_REPO`, 현재 디렉터리에서 찾은 체크아웃, 등록된 기본값 순으로 선택합니다.
기존 호스트에서 옮길 때는 암호화 Vault, 해당 Vault의 age 키와 Source 레지스트리를 준비합니다.
Private Source는 새 호스트에서도 해당 저장소를 읽을 수 있어야 합니다.

비대화형 `setup`은 기본 체크아웃을 등록합니다. 자동화에서 Workspace를 초기화하려면
`setup SOURCE` 또는 `setup empty`를 실행한 뒤 `apply`로 배포합니다. 초기화 후에는 해당 Vault의
age 키를 안전한 별도 위치에 백업하세요.

### 3. 일상적인 수정 및 배포

```sh
harness edit skill/example
harness apply
```

배포 전에 결과를 보고 싶으면 `apply --dry-run`을 실행합니다. `--verbose`는 충돌한 스킬 ID와
Provider 경로를 보여줍니다. 이미 승인했지만 아직 관리 링크가 없는 Provider의 첫 연결을
이번에만 미루려면 `apply --skip-provider NAME`을 사용합니다. 현재 Runtime을 가리키는 링크가
있는 Provider의 접근 해제는 `provider disconnect NAME`에서 합니다.

### 새 스킬 작성

Harness용 스킬을 처음 만들 때는 `skl-{pre|mid|post}-<목적>-{ljh|vpplab}` 형식의 ID로
`skill new`를 실행합니다. 예를 들어 개인 실행 단계 스킬은 `skl-mid-milestone-cycle-ljh`입니다.
출력 디렉터리는 미리 만들고, Harness Workspace에 추가할 때는 그 안의 `skill/`을 지정합니다.

```sh
harness skill new skl-mid-milestone-cycle-ljh --output ./drafts
# skill-creator로 SKILL.md 본문과 agents/openai.yaml 안내 문구를 작성
harness skill validate ./drafts/skl-mid-milestone-cycle-ljh
```

빌드에 포함된 검증기를 사용하므로 다른 프로젝트에서도 `harness skill validate <skill-dir>`로 검사합니다.
단일 스킬 검증은 파일 구조, v2.1 메타데이터와 composition 선언을 검사합니다.
다른 Capability 참조의 존재와 순환 여부는 Workspace 전체의 `harness apply --dry-run`에서 확인합니다.
카탈로그를 관리하는 번들에 추가하는 경우 해당 번들의 카탈로그도 재생성합니다.

### 4. 여러 파일 동시 편집 (고급)

여러 파일을 한꺼번에 수정하거나 배포 전 변경 사항을 미리 검토하려면 Workspace를 직접 엽니다.
`apply`를 실행하면 편집 내용을 저장한 뒤 Workspace를 닫고 Runtime을 갱신합니다.

```sh
harness edit --path
# 출력된 경로에서 파일들을 직접 수정

harness apply --dry-run  # 변경 사항 미리보기
harness apply            # 실제 저장 및 배포
```

`apply` 실행 결과는 다음 세 가지 상태로 명확히 구분됩니다.

- `PLANNED`: `--dry-run` 시뮬레이션 완료 (실제 변경 없음)
- `APPLIED`: Vault, Runtime 또는 Provider 연결 중 하나 이상이 갱신됨
- `UP_TO_DATE`: 검증을 통과했으나 변경된 내용이 없음

## Architecture Overview

```mermaid
flowchart LR
    V[Encrypted Vault] -->|open| W[Private Workspace]
    W -->|local validation| C[Candidate]
    S[Reviewed Git Sources] -->|project| C
    C -->|full validation| R[Managed Runtime]
    R -->|explicit approval| P[Native Providers]
```

- **Workspace vs Runtime:** Workspace는 사람이 편집하기 위한 복호화된 평문
  공간이고, Runtime은 AI Provider가 읽어가는 최종 생성물(Materialized
  result)입니다.
- **격리된 외부 Source:** 외부 Git Source는 검증 후보(Candidate) 단계에서만
  병합되며, 사용자의 Vault나 Workspace 원본을 절대 건드리지 않습니다.
- **스킬 표시:** Codex용 Runtime은 스킬 ID를 표시 이름으로 사용합니다. 스킬에 짧은 설명이나
  실행 문구가 빠져 있으면 `SKILL.md`의 설명과 스킬 ID로 채웁니다. 명시된 호출 정책,
  설명과 실행 문구는 유지합니다.
- **캐시 및 세대 관리:** 활성 Runtime은 교체가 완료되면 이전 버전을 자동으로
  정리합니다. 반면 외부 Source 캐시는 오프라인 재사용을 위해 유지되므로 필요할
  때 직접 정리하세요.
    ```sh
    harness source cache prune --dry-run
    harness source cache prune
    ```

_(참고: 전역 Nix store는 건드리지 않으므로 시스템의 Nix 도구를 통해 별도로 관리하세요.)_

## CLI Reference

| 명령 | 용도 |
| --- | --- |
| `harness` / `harness status [--format json]` | 상태와 다음 행동 확인 |
| `harness setup [SOURCE\|empty] [--repo PATH]` | 체크아웃 등록, Workspace 준비, 대화형 Provider 및 Claude 프로필 선택 |
| `harness edit [kind/id]` / `harness edit --path` | 편집기 실행 또는 Workspace 경로 출력 |
| `harness edit --apply [kind/id]` | 편집기 정상 종료 후 적용 |
| `harness apply [--dry-run] [--skip-provider NAME]` | 검증, 배포, 승인된 Provider 동기화 |
| `harness graph [kind/id]` | 외부 Source를 포함한 활성 Runtime의 구성 관계 조회 |
| `harness source status\|check\|pin` | 현재 핀 확인, 후보 조회, 검토한 SHA 저장 |
| `harness provider status\|connect\|disconnect` | 접근 상태 확인, 승인 및 해제 |
| `harness skill new ID --output DIR` / `harness skill validate DIR` | 스킬 초안 작성 및 단독 검증 |
| `harness completion [bash\|zsh\|fish]` | 셸 자동완성 설치 |

### 고급 운영과 복구

- `harness graph`는 Vault 키와 작업 잠금 없이 활성 Runtime을 읽습니다.
  `harness graph --format json`은 노드의 출처와 선언된 Tool 실행 조건을 표시합니다.
- DAG의 `DAG.yaml` 단계별 `capabilities`는 그래프의 `hints`에 반영합니다. 같은 참조가 `requires`에 있으면
  해당 선언을 사용합니다. 공통 DAG 스키마는 빌드와 함께 제공되며 기존 DAG별 제약이 있으면 함께 검사합니다.
- `harness apply`는 관리되는 Runtime의 dangling 활성 링크와 이전 후보 링크를 교체해 복구합니다.
  알 수 없거나 안전하지 않은 링크는 보존하고 중단합니다.
- `source cache prune --dry-run`으로 정리 대상을 보고, `source cache prune`으로 참조하지 않는 캐시를 삭제합니다.

### 외부 Git Source 관리

후보 커밋을 확인한 뒤, 검증이 끝난 **전체 커밋 해시(Full SHA)**를 명시적으로 고정합니다.
새 pin은 해당 커밋을 다시 가져와 선택 경로의 내용 digest를 레지스트리에 저장합니다.
기존 pin은 읽을 수 있으며 다시 고정할 때 검토 digest가 기록됩니다.
기존 시스템 credential helper를 우선 사용하고, `gh`가 PATH에 있으면 Harness가 GitHub CLI 인증을
fallback으로 사용합니다. Git 전역 설정을 수정할 필요는 없습니다.

`source/registry-sources.json`의 `phases`는 선택 사항입니다. 원본 스킬 ID에 `pre`, `mid`, `post`를
지정하면 Harness가 적용 후보의 디렉터리와 `SKILL.md`의 `name`을
`skl-<phase>-<원본 ID>-<Source 이름>`으로 설정합니다. 예를 들어 `pstack`의 `unslop`을 `post`로
지정하면 Codex에서 `$skl-post-unslop-pstack`으로 호출합니다. 지정하지 않은 스킬은 원본 ID를 유지합니다.
같은 ID가 이미 있으면 덮어쓰지 않고 충돌로 중단합니다. 컬렉션에 `"select_by_phase": true`를 설정하면
`phases`에 열거한 디렉터리만 고정 커밋에서 가져옵니다.

```sh
gh auth status

harness source check SOURCE
harness source pin SOURCE REVIEWED_FULL_SHA
harness apply --dry-run
harness apply
```

> 외부 저장소의 접근 권한이 철회되더라도 로컬 캐시는 자동으로 지워지지 않습니다.
> 삭제가 필요하면 `source cache prune`을 실행하세요.

### AI Provider 연결 관리

Provider는 단순 설정 데이터가 아니라 **Runtime 접근에 대한 별도의 보안 승인 경계**입니다.
연결 전 상태를 확인하고, 쓰지 않는 도구는 반드시 연결을 해제하세요.

```sh
harness provider status
harness provider connect codex
harness provider disconnect codex
```

### 네이티브 MCP 설정 조각

세 Provider 조각은 공개 카탈로그의 같은 `mcp_servers` 목록에서 생성합니다. 공개 스냅샷에서
`claude-config-fragment`, `codex-config-fragment`, `kiro-config-fragment` 패키지로 빌드할 수 있습니다.

| Provider | 적용 경로 |
| --- | --- |
| Claude Code | 팀과 공유하려면 조각의 `mcpServers`를 프로젝트 루트의 `.mcp.json`에 반영합니다. 사용자 범위는 `claude mcp add-json NAME ENTRY --scope user`로 서버 객체 하나를 등록합니다. |
| Codex | `$CODEX_HOME/config.toml` 또는 `~/.codex/config.toml`에 없는 `[mcp_servers.NAME]` 테이블만 추가합니다. 조각의 빈 `[tui]` 테이블은 기존 파일에 붙이지 않습니다. |
| Kiro | `~/.kiro/settings/mcp.json` 또는 프로젝트의 `.kiro/settings/mcp.json`에서 `mcpServers`에 없는 항목만 추가합니다. 새 항목은 `autoApprove: []`로 시작합니다. |

이름·전송 방식·URL이 같은 서버가 이미 있으면 기존 항목을 그대로 사용합니다. 전송 방식·URL이 다르면 적용을 멈추고
어느 설정을 쓸지 확인합니다. 기존 승인·인증·비활성화 설정과 다른 서버는 유지합니다. 프로젝트 설정과 사용자 설정이
겹치면 앱에서 유효한 출처와 서버를 확인합니다. [Claude MCP](https://code.claude.com/docs/en/mcp) ·
[Codex MCP](https://learn.chatgpt.com/docs/extend/mcp?surface=cli) · [Kiro MCP](https://kiro.dev/docs/mcp/configuration/)

### Claude Code 터미널 설정

대화형 `harness setup`에서 `~/.claude` 또는 `CLAUDE_CONFIG_DIR`의 정확한 경로를 확인해
Claude 설정 관리를 선택합니다. Runtime 스킬 접근 승인도 같은 화면에서 별도로 고릅니다. Enter는
기존 선택을 유지하고, `disable`은 이후 설정 배치를 중지합니다.

```sh
harness setup
harness apply --dry-run --verbose
harness apply
claude
```

`apply`는 Vim 입력 모드, INSERT의 `jj` 매핑, 스피너 팁, 상태줄 실행 명령을 관리합니다. 독립
상태줄 실행 파일을 프로필 안에 먼저 배치하고, 설정 변경이 있을 때 기존 파일을 백업한 뒤 교체합니다.
이미 일치하는 프로필은 파일을 다시 쓰지 않습니다. 권한·훅·환경·MCP·`subagentStatusLine`과 사용자
설정의 다른 상태줄 필드는 보존됩니다. 사용자 상태줄 명령과 충돌하면 해당 명령을 보존하고 중단합니다.
프로젝트 또는 관리 설정이 사용자 설정보다 우선할 수 있습니다. [설정 우선순위](https://code.claude.com/docs/en/settings#settings-precedence) ·
[Vim 매핑](https://code.claude.com/docs/en/settings-reference#viminsertmoderemaps) ·
[상태줄 설정](https://code.claude.com/docs/en/statusline)

사용자 설정이 이전 Harness 실행 파일을 호출한다면 해당 설치를 유지한 채 전환 빌드로 먼저
미리보기와 적용을 실행하고 기본 `claude`에서 상태줄을 확인합니다. 이전 실행 파일이 다른
위치에 있으면 `harness setup --claude-legacy-harness /absolute/path/to/harness`로 그 경로를 확인합니다.
전환 빌드를 건너뛰었다면 이전 설치를 복구한 후 이 절차를 실행합니다. 되돌릴 때는 적용 백업과
현재 값을 비교해 Harness가 바꾼 필드만 되돌리고, 이후 사용자 편집은 보존합니다. 이전 명령을
복원하기 전에 해당 명령을 지원하는 실행 파일을 복구합니다.

스킬 연결의 기본 위치는 `~/.claude/skills`, `~/.codex/skills`, `~/.kiro/skills`입니다.
`CLAUDE_CONFIG_DIR`과 `CODEX_HOME`은 Provider 설정 위치 재정의에 사용할 수 있습니다.
별도 프로필에서 스킬을 쓸 때는 해당 앱이 읽는 경로를 확인합니다. 설정 위치를 바꿔도 기존 Harness 링크는
기본 위치에 있습니다. [Claude 설정 경로](https://code.claude.com/docs/en/settings) ·
[Codex 스킬 위치](https://learn.chatgpt.com/docs/build-skills) · [Kiro 설정 범위](https://kiro.dev/docs/cli/chat/configuration/)

이전 Home Manager 구성에서 전환한 뒤 `PostToolUse:Bash hook failed`가 나타나면 `/hooks`에서 등록 출처를
확인하세요. `~/.claude/settings.json`에 예전 `~/.claude/hooks/*.sh` 경로가 남아 있다면, 파일을 백업한 뒤
실제로 사라진 스크립트를 가리키는 항목만 정리합니다. [Claude Code 훅 문제 해결](https://code.claude.com/docs/en/hooks-guide#hook-error-in-output)

## Security & Safety

암호화에는 [SOPS](https://github.com)와 [age](https://github.com)의 공식 CLI를 사용합니다.

- **민감 정보 격리:** `age` 개인키, 평문 Workspace, Source 레지스트리 및 캐시는
  Git이나 공개 Nix 입력에 절대 포함되지 않습니다.
- **엄격한 Source 검증:** 외부 Source는 HTTPS 기반 GitHub URL과 검토된 Full
  Commit SHA만 허용합니다.
- **검증기 출처:** CLI 빌드에 포함된 검증기를 사용합니다. 선택한 설정 체크아웃의 검증기 파일은 개발용입니다.
- **동시 저장 방지:** 한 Vault를 여러 Workspace에서 열 수 있습니다. 저장 시 같은 Vault 잠금을 사용하고 저장 직전에 기준값을 확인합니다.
- **무실행 검증:** 검증 과정 중 사용자의 Skill 스크립트, 플러그인, OAuth, Hook
  등을 절대 임의로 실행하거나 설치하지 않습니다.
- **안전한 롤백 보장:** 후보 검증에 실패하면 기존의 암호화 데이터(Ciphertext)와
  현재 활성화된 Runtime을 그대로 유지합니다.
- **Runtime 복구:** `apply`는 검증된 후보 Runtime을 만든 뒤 활성 링크를 교체합니다. 실패하면
  기존 활성 Runtime과 Vault 데이터를 보존합니다.
- **충돌 방지:** Provider 디렉터리에 충돌이나 외부 변경(drift)이 감지되면 사용자
  승인 없이 기존 파일을 덮어쓰지 않습니다.

## Development

전체 공개 의존성 검증, 테스트, 빌드를 한 번에 실행합니다.

```sh
just verify
```

코어 로직 수정 후 빠른 회귀 테스트(단위, 통합, CLI/Bash/Nix 시나리오, 성능 측정)를 돌릴 때는 `task`를 사용합니다.

```sh
task core
task core:perf   # Linux perf 기반 측정 (선택)
task core:trace  # Linux bpftrace 기반 추적 (선택)
```

_(성능 수치는 동일한 장비와 fixture에서의 전후 비교용이며, 다른 환경에 적용하는 절대 기준으로 삼지 않습니다.)_

## Contributing

Issue 제보와 Pull Request를 환영합니다.

1. **사전 논의:** 코드를 수정하기 전에 해결하려는 문제, 기대 동작, 보안 경계에 미치는 영향을 먼저 설명해 주세요.
2. **테스트 데이터:** 테스트 시 실제 개인 설정이나 자격증명 대신 반드시 가상의 합성(synthetic) fixture를 사용하세요.
3. **PR 작성:** 사용자 동작의 변화, 실행한 검증 명령어와 결과, 그리고 남아 있는 잠재적 위험 요소를 명시해 주세요.
4. **필수 검증:** PR 병합 전 아래 명령어가 모두 통과해야 합니다.
    ```sh
    just verify # 공개 경계, 전체 테스트, secret scan, 빌드
    task core  # 코어 단위·통합·시나리오·성능 회귀 테스트
    ```

> [!IMPORTANT]
>
> **보안 취약점 제보:** 보안 취약점이나 민감한 정보 유출 문제는 공개 Issue에
> 올리지 마시고, 저장소의 **Security 탭(Private vulnerability reporting)**을
> 통해 비공개로 제보해 주세요.

## Release

릴리스 태그는 저장소의 버전 메타데이터와 일치하는 `vMAJOR.MINOR.PATCH` 형식을 따릅니다.
릴리스 커밋에서 `just verify` 검증을 마친 뒤 annotated tag를 push하면
GitHub Actions가 자동으로 플랫폼별 바이너리 압축 파일, 체크섬, 릴리스 노트를 생성합니다.

_(이미 게시된 태그와 빌드 산출물은 덮어쓰지 않으며, 수정 사항이 생기면 반드시 새 패치 버전으로 릴리스합니다.)_

```sh
just verify
git tag -a v0.0.3 -m "v0.0.3"
git push origin main v0.0.3
```

## License

[MIT](./LICENSE)
