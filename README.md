# Tony's Agent Harness

여러 AI 도구를 같이 쓰다 보면 같은 스킬을 도구마다 복사하고, 바꾼 설정이 한쪽에만 남기
쉽습니다. Harness는 Claude Code, Codex, Kiro에서 같은 구성을 쓰면서 팀 내부 설정을
안전하게 보관하려고 만든 로컬 CLI입니다. 원본은 암호화된 Vault에 두고,
`harness apply`로 검증한 구성을 배포합니다.

## 설치

Nix와 `just`가 있는 환경에서는 저장소를 받아 설치합니다.

```sh
git clone https://github.com/vanillacake369/tonys-agent-harness.git
cd tonys-agent-harness
just install
export PATH="$HOME/.local/bin:$PATH"
harness --version
```

`just install`은 설치 디렉터리의 `.harness-package`에 Nix 패키지를 연결합니다.
체크아웃을 이동해도 `harness --version`으로 설치를 확인할 수 있습니다.
`status`와 `apply`에는 유효한 Harness 체크아웃이 필요합니다.

macOS와 Linux의 amd64·arm64용 패키지는 [GitHub Releases](https://github.com/vanillacake369/tonys-agent-harness/releases)에서도
받을 수 있습니다. 릴리스의 `install.sh`를 실행하려면 `gh`가 필요합니다.
패키지를 설치한 뒤에는 `sops`, `age`, `git`, `jq`, 검증용 셸 도구를 PATH에서 사용할 수 있어야 합니다.

## 처음 설정하기

저장소에서 `harness setup`을 실행합니다. 기존 번들이 있으면 디렉터리를 지정합니다.
처음부터 만들려면 `empty`를 고르고, `harness edit --path`가 출력한 Workspace의 `skill/`에
유효한 스킬을 추가합니다.

```sh
harness apply --dry-run
harness apply
harness status
```

미리보기와 적용 결과는 변경된 기능의 ID와 동작(`added`, `modified`, `removed`)을 한 줄씩 표시합니다.
`apply`는 Workspace 전체를 배포하므로, 의도하지 않은 ID가 보이면 적용하기 전에 확인하세요.
`--verbose`를 붙이면 Provider 경로 충돌의 상세가 추가됩니다.

`setup`에서 연결을 승인한 도구는 해당 Runtime의 전체 스킬을 읽을 수 있습니다.
연결 상태는 `harness provider status`에서 확인하고, 접근을 해제할 때는
`harness provider disconnect NAME`을 실행합니다.
`harness provider status --verbose`는 활성 Runtime 세대와 기능 수, Provider 디렉터리의 관리(`managed`)·
비관리(`unmanaged`) 항목 수, 대상이 없는 끊어진 링크(`dangling`)의 이름과 대상을 표시합니다.
끊어진 링크는 관리 또는 비관리 건수에도 포함됩니다. 순환하거나 권한이 없어 따라갈 수 없는 링크도 끊어진 링크로 셉니다.
점으로 시작하는 항목은 세지 않고, 이전 Harness 상태가 만든 링크는 비관리로 셉니다.
`apply`가 진행 중이면 상태와 건수가 서로 다른 시점을 가리킬 수 있습니다.
Harness는 비관리 항목을 보고만 하고 삭제하지 않습니다.

Vault를 백업할 때는 복호화에 필요한 age 키도 안전한 별도 위치에 보관하세요.
평문 Workspace와 age 키는 Git에 넣지 마세요.

### Vault 이력과 외부 Source 버전 확인

`harness apply`가 Vault를 바꾸면 이전 암호문과 새 암호문을 체크아웃 밖의 로컬 이력에 보관합니다.

```bash
harness vault history
harness vault restore ID --dry-run
harness vault restore ID
harness apply --dry-run
```

복원은 Vault 파일만 되돌립니다. 배포된 Runtime과 외부 Source의 고정 커밋은 바뀌지 않으므로,
`deployment_ready`와 미리보기를 확인한 뒤 `harness apply`로 배포하세요.
편집 공간이 열려 있으면 복원할 수 없습니다. Vault 파일을 옮겼다면 `harness vault relocate OLD_PATH`로 이력을 연결합니다.

이력은 `~/.local/share/tonys-agent-harness/vault-history`에 암호화된 상태로만 저장하며 자동으로 삭제하지 않습니다.
저장 당시의 age 키로만 복원할 수 있으므로 키를 바꿀 때는 이전 키도 보관하세요.
이력은 같은 기기에만 있으니 분실에 대비한 백업은 따로 필요합니다.

- `HARNESS_STATE`가 `~/.local/share/tonys-agent-harness`이거나 그 상위 디렉터리이면 이력을 둘 수 없어
  `edit`, `apply`, `source pin`이 중단됩니다. 상태 디렉터리를 다른 곳으로 지정하세요.
  `~/.local/share/tonys-agent-harness`의 경로에 심볼릭 링크가 있어도 중단됩니다.
- 이력 기록이 손상되면 오류에 표시된 디렉터리를 다른 곳으로 옮겨 보존한 뒤 다시 실행하세요.
  다음 저장부터 현재 Vault를 첫 버전으로 새 이력을 시작합니다.
  현재 Vault도 없거나 손상됐다면 옮긴 디렉터리의 `objects`에서 암호문을 꺼내 Vault 경로에 둔 뒤 다시 실행하세요.
- 다른 상태 디렉터리에서 열어 둔 편집본은 복원 후 바로 저장할 수 없습니다. 복원한 Vault와 내용을 맞춘 뒤 저장하세요.
- `UNVERIFIED`는 교체할 때 현재 키로 읽지 못한 파일이며 `vault restore`로 복원할 수 없습니다.
  암호문은 이력의 `objects`에 남으므로, 해당 키가 있으면 파일을 직접 꺼내 복구할 수 있습니다.

외부 Source는 원격 변경을 확인하고 검토한 커밋만 고정합니다.

```bash
harness source status --verbose
harness source check --all
harness source diff NAME FULL_SHA
harness source pin NAME FULL_SHA
harness apply --dry-run
harness apply
```

- `source status --verbose`는 네트워크 없이 고정한 커밋, 배포된 커밋, 배포 대기 여부를 비교합니다.
  확인할 수 없는 값은 `UNKNOWN`으로 표시합니다.
- `source check --all`은 모든 저장소의 원격 HEAD를 조회합니다. 하나라도 실패하면 종료 코드 `1`을 반환하지만
  성공한 결과는 함께 표시합니다. 원격 SHA가 다르다고 해서 업그레이드가 안전하다는 뜻은 아닙니다.
- `source diff`는 선택한 스킬의 파일 차이만 보여 주고 pin은 바꾸지 않습니다. 외부 스크립트도 실행하지 않습니다.
- `source pin`은 등록 파일을 즉시 변경하며, 다음 `apply`에서 고정된 커밋을 배포합니다.
- `source history NAME`은 과거 pin과 실제 배포에 사용한 선택 규칙을 보여 줍니다.
  배포 기록을 읽지 못하면 pin 이력만 경고와 함께 표시하며 종료 코드는 `0`입니다.
  이전 구성으로 돌아가려면 `--verbose`가 출력한 항목을 등록 파일에 다시 넣고 `apply --dry-run`으로 확인하세요.

pin 이력은 체크아웃별로 `~/.local/share/tonys-agent-harness/source-history`에, 배포 기록은 상태 디렉터리의
`deployments`에 사용자 전용 권한의 평문으로 저장합니다. **등록을 해제하거나 삭제한 비공개 저장소의 URL도 계속 남습니다.**
URL은 `source history --verbose`에서만 표시합니다. 이력을 다른 사람과 공유하지 마세요.

`apply`는 외부 스킬이 상대경로로 가리키는 형제 스킬이 배포 후에도 그 위치에 있는지 확인합니다.
끊긴 참조는 스킬, 파일, 경로와 함께 경고하지만 배포를 막거나 파일을 고치지 않습니다.
변수로 조합한 경로는 확인하지 못합니다.

자세한 내용은 [현재 동작과 알려진 문제](specs/harness-lifecycle/requirements.md)와
[이력 관리 및 갱신 설계안](specs/harness-lifecycle/design.md)을 참고하세요.

## 설정 바꾸기

스킬 하나를 편집할 때는 `harness edit skill/ID`, 여러 파일을 편집할 때는
`harness edit --path`를 사용합니다. 변경을 미리 본 뒤 적용합니다.

```sh
harness apply --dry-run
harness apply
```

`harness graph`에서 배포된 설정의 관계를 확인할 수 있습니다.
컬렉션의 `select_by_phase`를 켜면 `phases`에 지정한 스킬만 가져옵니다.
전체 컬렉션에서 명시 선택으로 바꿀 때는 선택 경로를 검토한 뒤 같은 커밋으로 다시 pin해
선택한 트리의 해시를 기록하세요. `harness apply --dry-run`으로 배포 변경을 확인합니다.

### Provider 터미널 설정과 MCP

`harness apply`는 현재 프로필에 카탈로그의 터미널 설정과 MCP 선언을 적용합니다.
스킬 접근 권한은 `harness provider connect`와 `disconnect`로 관리합니다.
설정 파일별 변경은 `harness apply --dry-run --format json`의 `provider_settings`에서 확인하세요.

| Provider | 터미널 설정 | MCP 설정 |
| --- | --- | --- |
| Claude Code | `~/.claude/settings.json` 또는 `CLAUDE_CONFIG_DIR` 프로필의 `settings.json` | `harness apply --claude-project /absolute/project`가 지정한 프로젝트의 `.mcp.json`. `harness setup --claude-project /absolute/project`는 경로를 기억합니다. |
| Codex | `~/.codex/config.toml` 또는 `CODEX_HOME` 프로필의 `config.toml` | 같은 파일의 `mcp_servers` |
| Kiro | `~/.kiro/settings/cli.json` 또는 `KIRO_HOME` 프로필의 `settings/cli.json` | 같은 설정 디렉터리의 `mcp.json` |

Claude Code의 기본 상태줄은 `jq`로 한 줄을 표시합니다. 기존 Claude HUD 같은 사용자 상태줄이 있으면
`preserved_keys`에 `statusLine`을 표시하고 같은 파일의 다른 선언만 병합합니다.
이전 `harness provider claude-statusline` 콜백을 전환하려면
`harness setup --claude-legacy-harness /absolute/path/to/harness`로 사용할 콜백 경로를 지정한 뒤
`harness apply --dry-run`과 `harness apply`를 실행합니다. 경로는 기존 `statusLine.command`에 기록된
실행 파일과 같아야 합니다. 이전 버전이 복사한 해시 경로를 사용하는 경우에는 해당 실행 파일을
보존한 상태에서 미리보기와 적용을 실행합니다.

기존 파일을 교체할 때는 먼저 백업합니다. 유효한 Kiro MCP 엔트리가 선언과 충돌하면
`mcp.json` 전체를 보존하고 다른 파일은 계속 처리합니다. 결과에는 `SKIPPED_CONFLICT`와 보류 건수
`skipped_conflict_count`가 표시됩니다. 잘못된 설정 구조, 경로, 소유권은 사전 점검에서 적용을 차단합니다.

## 개발

```sh
just verify
just core
```

테스트에는 합성 fixture를 사용하세요. 보안 문제는 [GitHub의 비공개 제보](https://github.com/vanillacake369/tonys-agent-harness/security/advisories/new)로
알려주세요. 릴리스는 `cli/version.txt`와 일치하는 annotated tag를 push하면 GitHub Actions가 게시합니다.

## 라이선스

[MIT](./LICENSE)
