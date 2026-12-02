# Tony's Agent Harness

여러 AI 도구를 같이 쓰다 보면 같은 스킬을 도구마다 복사하고, 바꾼 설정이 한쪽에만 남기
쉽습니다. Harness는 Claude Code, Codex, Kiro에서 같은 구성을 쓰면서 팀 내부 설정을
안전하게 보관하려고 만든 로컬 CLI입니다. 원본은 암호화된 Vault에 두고,
`harness apply`로 검증한 구성을 승인한 도구에 배포합니다.

## 설치

Nix와 `just`가 있는 환경에서는 저장소를 받아 설치합니다.

```sh
git clone https://github.com/vanillacake369/tonys-agent-harness.git
cd tonys-agent-harness
just install
export PATH="$HOME/.local/bin:$PATH"
harness --version
```

macOS와 Linux의 amd64·arm64용 패키지는 [GitHub Releases](https://github.com/vanillacake369/tonys-agent-harness/releases)에서도
받을 수 있습니다. 릴리스의 `install.sh`를 실행하려면 `gh`가 필요합니다.
패키지를 설치한 뒤에는 `sops`, `age`, `git`, 검증용 셸 도구를 PATH에서 사용할 수 있어야 합니다.

## 처음 설정하기

저장소에서 `harness setup`을 실행합니다. 기존 번들이 있으면 디렉터리를 지정합니다.
처음부터 만들려면 `empty`를 고르고, `harness edit --path`가 출력한 Workspace의 `skill/`에
유효한 스킬을 추가합니다.

```sh
harness apply --dry-run --verbose
harness apply
harness status
```

`setup`에서 연결을 승인한 도구는 해당 Runtime의 전체 스킬을 읽을 수 있습니다.
연결 상태는 `harness provider status`에서 확인하고, 접근을 해제할 때는
`harness provider disconnect NAME`을 실행합니다.

Vault를 백업할 때는 복호화에 필요한 age 키도 안전한 별도 위치에 보관하세요.
평문 Workspace와 age 키는 Git에 넣지 마세요.

## 설정 바꾸기

스킬 하나를 편집할 때는 `harness edit skill/ID`, 여러 파일을 편집할 때는
`harness edit --path`를 사용합니다. 변경을 미리 본 뒤 적용합니다.

```sh
harness apply --dry-run
harness apply
```

`harness graph`에서 배포된 설정의 관계를 확인할 수 있습니다.
외부 Source는 `harness source check NAME`으로 후보를 보고,
검토한 커밋만 `harness source pin NAME FULL_SHA`로 고정합니다.
다른 명령은 `harness --help`에서 확인할 수 있습니다.

### Claude Code 터미널 설정

`harness setup`에서 `~/.claude` 또는 `CLAUDE_CONFIG_DIR` 경로를 확인하고
터미널 설정 관리를 선택합니다. 스킬 접근 승인은 별도입니다.
`harness apply`가 해당 프로필에 상태줄을 설치하면 평소처럼 `claude`를 실행하면 됩니다.

기존 로컬 빌드의 콜백을 쓰는 경우에는 이전 실행 파일을 유지한 채 전환 빌드로 적용합니다.
이전 실행 파일을 직접 지정하려면 `harness setup --claude-legacy-harness /absolute/path/to/harness`를
사용합니다. 기본 `claude`에서 새 상태줄이 표시된 뒤 기존 설치를 교체합니다.

## 개발

```sh
just verify
task core
```

테스트에는 합성 fixture를 사용하세요. 보안 문제는 [GitHub의 비공개 제보](https://github.com/vanillacake369/tonys-agent-harness/security/advisories/new)로
알려주세요. 릴리스는 `cli/version.txt`와 일치하는 annotated tag를 push하면 GitHub Actions가 게시합니다.

## 라이선스

[MIT](./LICENSE)
