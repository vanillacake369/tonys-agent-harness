# 배포 안정화와 Vault·Source 버전 관리 설계안

관련 문서 · [현재 동작과 재현 사례](requirements.md) · [기존 Provider 충돌 정책](../provider-native-conflict/design.md)

**제안 단계** — 아래 새 명령과 상태는 CLI 0.0.7에 추가할 후보이다. M1(F1~F4), M2(V1), M3(V2·F5)를 구현했고 배포하지 않았다.
우선 목표는 잘못된 변경을 되돌릴 수 있게 하고, 외부 저장소에서 검토할 변경을 찾는 수고를 줄이는 것이다.
전체 흐름과 호출 순서는 [5절](#5-전체-흐름과-코드-구조)에 정리했다.

### 진행 상태

| 마일스톤 | 범위 | 상태 |
| --- | --- | --- |
| M1 | F1~F4 결함 수정 | 구현 완료, 미배포 |
| M2 | V1 Vault 이력과 복원 | 구현 완료, 미배포 |
| M3 | V2 Source 이력·비교, 배포 기록, F5 끊긴 참조 경고 | 구현 완료, 미배포 |

M1은 `ops/check-all.sh`와 합성 CLI 시나리오를 통과했고, 독립 리뷰 2회에서 확인한 지적 6건을 반영했다.
실제 Nix 빌드(`just verify`), Linux, 강제 종료 실험은 실행하지 않았다.

M2도 `ops/check-all.sh`와 합성 CLI 시나리오를 통과했다. `apply` 실행 중 강제 종료를 60회 반복해 편집 내용 유실이나 복구 실패가 없음을 확인했다.
독립 리뷰 2회에서 확인한 지적 13건을 반영했다. 2차 리뷰의 P3 4건을 고친 뒤에는 세 번째 리뷰 없이 테스트로 확인했다.
Nix 빌드, Linux, 실제 디스크 용량 부족, 전원 차단은 실행하지 않았다.

M3는 `ops/check-all.sh`와 로컬 Git 대역을 쓴 CLI 시나리오를 통과했다. 새 버전으로 배포하고 Provider를 연결한 뒤 0.0.7이
활성 세대와 승인 파일을 읽는 것도 확인했다. pin 도중 강제 종료를 80회 반복해 등록 파일 손상이 없었다.
독립 리뷰 2회에서 확인한 지적 9건을 반영했다. 2차 리뷰의 P3 2건을 고친 뒤에는 세 번째 리뷰 없이 테스트로 확인했다.
Nix 빌드, Linux, 실제 GitHub 접근, 실제 디스크 용량 부족은 실행하지 않았다.

### 확정한 결정 · 2026-12-23

| ID | 결정 | 구현 시점 |
| --- | --- | --- |
| D1 | 사용자 전용 권한의 평문 pin 이력을 허용한다. | V2 |
| D2 | 체크아웃별 독립 이력을 만들고 기존 이력은 보존한다. | V2 |
| D3 | `harness source relocate OLD_PATH`로 명시적 이전을 지원한다. | 후속 마일스톤 |
| D4 | 구조적으로 안전한 과거 Vault의 복원을 허용한다. | V1 |
| D5 | 관계와 계약 오류는 배포 단계에서 차단한다. | F3 → V1 |
| D6 | F5는 끊긴 참조를 배포 전에 경고하는 데 그친다. 원본, 스킬 선택, 배치는 바꾸지 않는다. | M3 |

## 1. 어떤 버전을 기록할 것인가

예를 들어 Vault에 암호문 ①이 있고 Source가 A인 상태에서 Source만 B로 고정하면 배포 전후에 같은 암호문을 사용한다.
이때 암호문 ①만 복원하면 A로 돌아가지 않는다. 반대로 pin만 A로 되돌리면 로컬에서 편집한 스킬은 그대로다.

| 시점 | 현재 Vault | 다음 적용에 쓸 pin | 활성 Runtime 입력 | 사용자가 확인할 내용 |
| --- | --- | --- | --- | --- |
| 최초 배포 | 암호문 ① | A | 암호문 ① + A | 일치 |
| B 검토 후 pin | 암호문 ① | B | 암호문 ① + A | 배포 대기 |
| B 적용 성공 | 암호문 ① | B | 암호문 ① + B | Vault 새 버전 없음 |
| 로컬 변경 저장 후 활성화 실패 | 암호문 ② | B | 암호문 ① + B | Vault 저장 완료, 활성화 재시도 필요 |
| 재시도 성공 | 암호문 ② | B | 암호문 ② + B | 암호문 ② 중복 생성 없음 |

Runtime 활성화 후 Provider 쓰기만 실패했다면 활성 입력은 이미 바뀌었다.
[기존 단계별 보고](../../core/deployment-apply.go#L50)를 유지하고, 활성 버전과 각 Provider의 결과를 별도로 표시한다.

### 기록 단위와 위치

Vault는 여러 체크아웃이 공유할 수 있지만 Source 등록 파일은 체크아웃마다 있다. 따라서 이력을 하나로 합치지 않는다.
`<data>`는 `~/.local/share/tonys-agent-harness`를 뜻하며 모든 디렉터리는 `0700`, 파일은 `0600`으로 만든다.

| 기록 | 소유 단위 | 제안 위치 | 쓰기 시점 |
| --- | --- | --- | --- |
| Vault 이력 | Vault 절대경로 | `<data>/vault-history/<Vault 경로 해시>/` | 암호문 교체 전후 |
| pin 이력 | 체크아웃 절대경로 | `<data>/source-history/<체크아웃 경로 해시>/` | 등록 파일 교체 전후 |
| 배포 기록 | 상태 디렉터리 | `<state>/deployments/` | Runtime 활성화 이후 |

- **내용 ID와 이력 ID를 분리한다.** 암호문 파일은 SHA-256으로 저장하고, 변경마다 고유한 이력 ID를 부여한다.
  암호문 ①을 복원하면 내용 ID는 같지만 이력 ID, 시각, 직전 기록은 다르다.
- **같은 평문도 암호화할 때마다 암호문 SHA가 달라진다.** 배포한 내용은 Source를 합치기 전 로컬 원본의
  평문 트리 해시로 식별한다. 배포 시점의 암호문 SHA도 함께 기록해 복호화 없이 비교할 수 있게 한다.
- 체크아웃 이동, 추가 clone, Git worktree는 각각 새 pin 이력으로 시작한다. 기존 기록은 보존하고 자동으로 연결하지 않는다.
- 후속 `source relocate`는 기존 이력의 마지막 등록 파일 지문과 현재 등록 파일을 비교한다.
  양쪽 이력을 정해진 순서로 잠근 뒤 연결하며, 대상에 이미 이력이 있으면 병합하지 않고 중단한다.
- `<data>`가 체크아웃, `/nix/store` 또는 상태 디렉터리 안에 있거나 경로에 링크가 있으면 사유와 함께 거부한다.
  `0700`은 새 이력 디렉터리에 적용한다. `<data>` 자체는 본인 소유이고 다른 사용자가 쓸 수 없으면 허용한다.
- 이력 루트는 `loadConfig`에서만 정하고 `config`로 전달한다. 값이 비어 있으면 오류를 반환해
  테스트가 실제 사용자 디렉터리에 쓰지 않게 한다. 기록에는 `schema_version`을 넣는다.

## 2. V1 · 암호문 이력과 복원

### 보관 방식

기본안은 **체크아웃 밖의 사용자 전용 로컬 이력**이다. `.gitignore`와
[Nix 공개 입력 제한](../../ops/check-boundary.sh)을 유지한다. 공개 Git에 암호문을 강제로 추가하지 않는다.

- Vault별로 보관 위치를 구분한다. 같은 Vault를 여러 상태에서 사용해도 하나의 이력과
  [Vault 잠금](../../core/state-config.go#L173)을 공유한다. 경로 이동은 `harness vault relocate OLD_PATH`로 처리한다.
  현재 Vault의 지문이 기존 이력에 있고 새 경로에 이력이 없을 때만 이전한다.
- 이미 검증한 암호문 바이트를 내용 ID로 보관한다. 이력 ID마다 시각, 직전 이력 ID, 종류, 결과를 기록한다.
  동일한 내용을 다시 적용하면 현재 암호문과 이력을 모두 유지한다.
- 암호문과 이력 파일은 사용자 전용 권한으로 관리한다. 평문, age 개인 키, 인증 정보는 넣지 않는다.
  Source URL과 선택 규칙은 Vault 이력에 넣지 않는다. 일반 목록에는 식별자, 시각, 종류만 표시한다.
- 이력은 저장 당시의 age 키로만 복호화할 수 있다. 키를 교체하기 전에 과거 키도 보관하도록 안내한다.
- 기기 분실에 대비하려면 이력과 복호화 키를 각각 안전한 위치에 별도 백업해야 한다.
  초기 버전은 원격 전송과 자동 삭제를 하지 않는다. 정리 기능은 보존 대상과 삭제량을 먼저 보여 준다.

### 쓰기와 장애 복구

1. 모든 사전 검사를 통과하고 실제 Vault 변경이 있을 때만 저장을 시작한다.
   작업 잠금 다음에 Vault 잠금을 획득하고 편집본과 기준 지문을 재확인한다.
2. 기존 [왕복 검증](../../core/vault-crypto.go#L387)을 유지한다.
   처음 이력을 도입하는 경우 기존 암호문도 보존한다. 최초 생성이면 이전 버전은 비어 있다.
3. 이전 파일과 검증한 후보를 안전하게 보관하고 교체 예정 기록을 남긴다.
   이 단계에서 용량 부족이나 쓰기 오류가 나면 현재 Vault와 활성 세대를 유지한다.
4. 기준 지문을 다시 확인하고 현재 파일을 원자적으로 교체한다. 실제 지문이 후보와 일치하면 이력을 확정한다.
   편집본은 `stage-*`로 이름을 바꾼 뒤 삭제한다. 일부만 삭제된 편집본을 다음 저장에 사용하지 않기 위해서다.
5. 이력 확정 실패나 디렉터리 동기화 오류는 교체된 것으로 분류하고 그 사실과 함께 보고한다.
   `status`와 미리보기는 복구 작업을 실행하지 않고 `harness apply`로 마무리하도록 안내한다.

교체 직후 중단되면 편집본의 `workspace.base`는 이전 지문에 머문다. 기존 명령은 이 지문을 먼저 검사해 모두 실패하므로,
쓰기 명령은 작업 잠금과 Vault 잠금을 잡고 **기준 지문을 검사하기 전에** 최신 기록을 확인한다.
기록에는 쓰기를 수행한 상태의 식별자와 이전·후보 지문을 남긴다.

| 최신 기록과 현재 Vault | 처리 |
| --- | --- |
| 미완료, 현재 지문이 이전과 일치 | 교체되지 않은 것으로 닫고 계속 |
| 미완료, 현재 지문이 후보와 일치 | 교체된 것으로 확정하고 계속 |
| 미완료, 둘 다 아님 | `apply`는 중단. `vault restore ID`는 현재 바이트를 보존하고 기록을 `ABANDONED`로 닫은 뒤 진행. 편집본이 열려 있으면 상태 디렉터리 밖으로 옮긴 뒤 복원 |
| 확정, 현재 지문이 최신 이력과 다름 | 0.0.7이나 사용자가 교체한 것으로 보고 현재 바이트를 `EXTERNAL`로 보존한 뒤 진행 |

편집본을 저장할 때는 교체 전에 `workspace.base`의 둘째 줄에 후보 지문을 적는다.
현재 Vault가 이 후보와 일치할 때만 `workspace.base`를 후보 지문으로 갱신한다.
이력 기록만으로는 중단된 저장과 그 뒤에 새로 연 편집본을 구분할 수 없어 기준을 옮기는 근거로 쓰지 않는다.
편집본을 열거나 닫으면 후보 지문도 사라지므로 다른 상태의 저장이나 이력 밖의 교체를 자신의 기준으로 채택하지 않는다.
후보 지문이 남은 편집본을 0.0.7로 저장하면 거부된다. 새 버전의 `harness apply`로 마무리한다.

현재 버전의 보관본이 손상되거나 사라졌으면 교체 전에 현재 파일로 다시 보관한다.
기록 파일을 읽을 수 없으면 쓰기와 조회를 중단하고, 이력 디렉터리를 옮겨 보존한 뒤 다시 시도하도록 안내한다.
옮긴 뒤의 첫 저장은 현재 Vault를 `IMPORTED`로 보존하고 새 이력을 시작한다.
이력 때문에 `apply`가 막힐 구성과 상태는 `apply --dry-run`도 같은 이유로 거부한다.

### 복원 절차

| 제안 명령 | 의미 |
| --- | --- |
| `harness vault history` | 현재 버전과 이전 버전 목록을 복호화 없이 조회 |
| `harness vault restore ID --dry-run` | 선택한 암호문의 무결성·복호화·호환성을 확인하고 현재 pin 기준으로 변경될 ID를 표시 |
| `harness vault restore ID` | 현재 버전을 보존한 뒤 선택한 암호문 바이트로 교체하고 새 이력 ID를 부여. Runtime과 pin은 유지 |
| `harness vault relocate OLD_PATH` | 이동한 Vault에 기존 이력을 연결. 암호문, Runtime, pin은 유지 |
| 기존 `harness apply --dry-run` 및 `harness apply` | 복원한 원본과 현재 선택한 Source를 함께 검토한 뒤 배포 |

편집본이 열려 있거나 선택한 이력이 손상됐거나 복호화할 수 없으면 복원을 차단한다.
과거의 Source 조합이 필요하면 배포 기록의 pin과 선택 규칙을 보여 주고 개별 검토를 거쳐 복구한다.

현재 Vault의 상태에 따라 다음과 같이 처리한다.

| 현재 Vault | 처리 |
| --- | --- |
| 정상 | 현재 암호문을 보존한 뒤 교체 |
| 파일 없음 | 직전 상태를 `ABSENT`로 기록하고 복원. 활성 Runtime은 그대로 유지 |
| 일반 파일이지만 복호화 실패 | 원본 바이트를 `UNVERIFIED`로 보존한 뒤 복원. 이 항목은 복원 대상으로 선택할 수 없음 |
| 링크 등 안전하지 않은 파일 | 파일을 그대로 두고 차단 |

[기존 공통 진입점](../../core/config-reconcile.go#L443)은 Vault와 편집본이 모두 없으면 실행을 거부한다.
`vault history`와 `vault restore`는 이 조건 대신 해당 Vault 경로의 이력이 있는지 확인한다.

검증 수준은 단계별로 구분한다. 따라서 F3 수정이 선행돼야 한다.

| 검증 항목 | 복원 | 편집본 열기 | 배포 |
| --- | --- | --- | --- |
| 암호문 무결성과 복호화 | 필수 | 암호문을 읽을 때 필수 | 암호문을 읽을 때 필수 |
| 경로 탈출, 심볼릭 링크, 특수 파일 | 차단 | 차단 | 차단 |
| 안전하지 않은 파일 구조 | 차단 | 차단 | 차단 |
| 누락된 외부 스킬 참조 | 경고 | 허용 | 차단 |
| 순환 의존성 | 경고 | 허용 | 차단 |
| 현재 Skill 계약 불일치 | 경고 | 허용 | 차단 |
| 외부 Source 확보 불가 | 확인 불가 표시 | 허용 | 후보를 구성할 수 없으면 차단 |

복원 성공과 배포 가능 여부는 별도로 보고한다.

```text
RESTORED
vault_changed=true
runtime_changed=false
source_pins_changed=false
deployment_ready=false
```

`deployment_ready`는 `true`, `false`, `unknown` 중 하나다. 복원은 로컬 캐시만 사용하고 네트워크에 접근하지 않는다.
기존 `validate`는 첫 오류만 반환하므로 오류를 모두 모아 분류한다. 누락된 참조 외의 오류가 하나라도 있으면 `false`다.
그런 오류가 없고 캐시에 없는 고정 Source가 있으면 `unknown`이다. 그 Source의 ID 충돌이나 계약 위반을 확인할 수 없기 때문이다.
모든 Source가 캐시에 있는데 참조가 누락됐으면 `false`다. 카탈로그 불일치와 Source ID 충돌도 판정에 포함한다.
`true`도 관계와 계약 검증만 뜻한다. Provider 충돌은 `harness apply --dry-run`에서 확인한다.

변경될 ID는 현재 Vault와 선택한 Vault의 로컬 ID를 비교한 결과다. 현재 Vault를 읽을 수 없으면 비교 불가로 표시한다.
현재와 암호문이나 복호화한 내용이 같은 버전을 복원하면 새 기록을 만들지 않는다. 다른 상태에서 열린 편집본은 알 수 없으므로 그쪽 저장이 막힐 수 있다고 안내한다.
`vault history`는 상태 디렉터리를 만들지 않도록 `withState` 밖에서 읽는다.
`vault relocate`는 옛 경로에 Vault가 남아 있으면 거부하고, 잠금 안에서 이력 디렉터리의 이름을 한 번에 바꾼다.
누락된 외부 의존성은 배포 전에 알린다. Provider 연결·설정과 키는 Vault 복원 대상에서 제외한다.

## 3. V2 · 외부 Source 갱신

### 후보 발견과 검토

| 제안 명령 | 표시하거나 처리할 내용 |
| --- | --- |
| `harness source status --verbose` | 로컬 pin, 활성 세대에 기록한 SHA, 배포 대기 여부. 네트워크 접근 없음 |
| `harness source check --all --format json` | Source별 pin, 원격 HEAD, 조회 시각, 일치 여부, 조회 실패 원인 |
| `harness source diff NAME FULL_SHA` | 현재 선택 규칙대로 두 커밋을 비교해 추가·변경·삭제된 스킬, 경로 누락과 ID 충돌을 표시 |
| 기존 `harness source pin NAME FULL_SHA` | 사용자가 검토한 정확한 커밋만 고정하고 이전 선택 정보를 보관 |
| `harness source history NAME` | pin 이력과 배포 기록을 구분해 SHA, 선택 규칙, 시각을 표시. URL은 `--verbose`에서만 표시 |
| 기존 `harness apply --dry-run` 및 `harness apply` | 전체 후보와 설정을 검사하고 배포한 뒤 실제 활성 SHA를 대조 |

1. 일반 `status`와 `apply`에서 원격 최신 버전을 탐색하지 않는다. 명시적 조회에서도 등록 파일과 pin을 유지한다.
2. 원격 결과는 `SAME`, `DIFFERENT`, `UNPINNED`, `UNKNOWN`으로 구분한다.
   일부 조회가 실패해도 성공한 행을 함께 출력하고 종료 코드는 실패로 반환한다.
   HEAD 차이만으로 더 최신이거나 업그레이드가 안전하다고 판정하지 않는다.
3. [선택 경로](../../core/source-reconcile.go#L164)의 파일 내용과 실행 비트를 비교한다.
   SHA·출처 기록만 바뀐 경우와 실제 파일이 바뀐 경우를 구분한다.
   임시 후보만 사용하며 외부 스킬 스크립트, 설치 명령, 훅을 실행하지 않는다.
   현재 가져오기는 선택 경로가 하나라도 없으면 전체가 실패하므로, 비교할 때는 경로별 존재 여부를 먼저 확인한다.
   로컬 스킬과의 ID 충돌은 활성 세대를 기준으로 표시한다. 미배포 편집본까지 포함한 판정은 `apply --dry-run`에서 한다.
4. pin 시점에 검토한 전체 SHA와 선택 규칙을 재확인한다. 그 사이 원격 HEAD가 이동해도 새 HEAD로 대체하지 않는다.
   [기존 등록 파일 재검증](../../core/source-reconcile.go#L426)과 선택 트리 해시 검증을 유지한다.
5. pin 이력에는 변경 전후의 저장소 URL, SHA, 경로, ID, 컬렉션 여부, phase 매핑, 선택 방식과 검토한 트리 해시를 남긴다.
   같은 내용으로 다시 pin하면 새 이력을 만들지 않는다.
   등록 파일과 같은 정보이므로 사용자 전용 권한의 평문으로 저장한다. 암호화하면 현재 키 없이 동작하는
   `source pin`에 age 키가 필요해진다. 교체 예정 기록 → 등록 파일 교체 → 확정 순서로 쓰고,
   중단되면 다음 pin 작업에서 등록 파일의 지문으로 교체 여부를 판정한다. 직접 편집되어 판정할 수 없으면
   `UNKNOWN`으로 닫고 현재 파일을 새 기준으로 삼는다.
   서로 다른 상태에서 같은 체크아웃을 사용할 수 있으므로 작업 잠금 다음에 pin 이력 잠금을 획득한다.
   토큰, 자격증명, 인증 헤더, 스킬 본문은 저장하지 않는다. [URL 형식 검사](../../core/source-reconcile.go#L41)를 유지한다.
   **평문 이력에는 등록을 해제하거나 삭제한 비공개 저장소의 URL도 계속 남는다.** 이 사실을 사용자 문서에 안내한다.
   보안 요구가 높아지면 공개키로 암호화하고 조회할 때만 개인 키를 요구하는 방식을 검토한다.
6. 배포 기록에는 평문 트리 해시, 암호문 SHA, Source별 선택 정보 전체, CLI 버전, 세대 이름을 남긴다.
   `phases`만 수정하면 pin 없이도 배포 ID가 바뀌므로 pin 이력이나 선택 규칙의 지문만으로는 복구할 수 없다.
   저장 금지 항목과 URL 출력 규칙은 pin 이력과 같다.
   기록은 활성화 이후의 별도 단계이며, 실패하면 활성화 완료와 구분해 보고한다.
   Runtime은 이미 바뀌었으므로 Provider 반영은 계속하고 종료 코드는 실패로 반환한다.
   입력 또는 활성 세대 이름이 마지막 기록과 다르면 Runtime 변경이 없어도 `apply`에서 기록을 보완한다.
   CLI 버전만 달라진 경우는 새 기록을 만들지 않는다.
   기록할 선택 정보는 후보를 만들 때 실제로 읽은 값을 전달받고, 활성화 뒤 등록 파일을 다시 읽지 않는다.
   JSON의 `phase_results`에 `deployment_record`를 추가한다. 기록에 실패하면 전체 결과는 `INCOMPLETE`다.
7. 배포 기록을 활성 세대 안에 넣지 않는다. 세대 전체의 해시로 변경 여부를 판단하므로 CLI 버전이나 암호문 SHA가
   바뀔 때마다 재배포된다. 후보 세대는 암호화 전에 완성돼 암호문 SHA를 미리 넣을 수도 없다.
   또한 CLI 0.0.7은 세대에 [모르는 파일](../../core/runtime-generation.go#L338)이 있으면 실패한다.
8. 활성 SHA는 기존 그래프의 출처 기록에서 읽는다. 출처가 없거나 같은 Source에 여러 SHA가 보이면 확인 불가로 표시한다.
   배포 기록이 없거나 세대 이름이 다르면 SHA는 표시하고 배포 대기 여부만 `UNKNOWN`으로 둔다.
   배포 기록으로 배포하지 않은 Source임을 확인하면 활성 SHA를 `NONE`으로 표시한다.
   등록을 해제했지만 아직 배포된 Source도 배포 대기로 표시한다.
   상태 디렉터리가 다른 체크아웃이나 Vault에 묶여 있으면 그 배포 정보를 쓰지 않고 `UNKNOWN`과 경고를 표시한다.
   `source history`는 등록 파일이 손상됐어도 기록이 있으면 표시한다.
9. `source diff`도 작업 잠금을 잡아 다른 작업이 임시 파일을 지우지 않게 한다. 고정하지 않은 Source는 모두 추가로 표시한다.
   `check`의 `NAME`과 `--all`은 함께 쓸 수 없고, `UNPINNED`만으로는 실패로 처리하지 않는다.
   캐시 정리 후 과거 커밋을 가져올 수 없으면 복구 불가로 알린다. 임의의 다른 커밋을 쓰지 않는다.

첫 범위는 기본 브랜치 HEAD와 명시한 전체 SHA다. 태그·릴리스 추적, 자동 갱신, 주기적 조회는 포함하지 않는다.

## 4. 기존 결함 수정 순서와 회귀 테스트

| 순서 | 대상 | 구현 방향과 합성 테스트 |
| --- | --- | --- |
| 1 | F1 | `os.ReadDir`로 직접 자식만 검사한다. 코드가 만드는 `stage-[종류-]숫자` 형식의 실제 디렉터리만 지운다. 관리 임시 디렉터리, 유사 이름, 링크, 이웃 상태를 함께 두고 삭제 범위를 확인한다. `state[1]` 자신의 임시 평문 정리와 `state[` 경로도 검증한다. |
| 2 | F2 | 승인 당시 경로를 별도 파일에 저장하고 기존 승인 파일의 내용은 유지한다. 아래 F2 규칙을 따른다. 연결 해제 후 양쪽 경로와 비관리 항목, 0.0.7 호환성을 확인한다. |
| 3 | F3 | 편집본을 열 때는 [파일 구조](../../core/capability-validate.go#L400)만 검사하고 관계와 개별 계약은 배포할 때 검증한다. `lock`은 CLI에서 호출하지 않지만 저장 동작이므로 배포와 같은 전체 검증을 유지한다. 종류별 디렉터리 누락은 계약 오류로 보고 편집기 선택 목록에서는 건너뛴다. 배포 → 오프라인 편집 → 잘못된 참조 차단 → 수정 후 재배포를 검증한다. |
| 4 | F4 | 계획에 사용한 전체 대상 목록을 쓰기 직전 검증에 전달해 승인 기록을 다시 읽는다. 구형 기록, 실제 동시 변경, 무변경 재시도를 검증한다. |
| 5 | V1 | [V1-R1~R15](requirements.md#3-v1v2-수용-기준)을 검증한다. 동시 편집과 복원 후 재배포도 포함한다. |
| 6 | V2·F5 | [V2-R1~R13](requirements.md#3-v1v2-수용-기준)을 검증한다. 로컬 Git 대역으로 원격 차이, 선택 외 변경, 일부 실패, pin 후 배포 실패와 복귀를 확인한다. 형제 참조는 정적으로 검사한다. |
| 7 | U1–U6·C1–C4 | CLI 계약과 실제 테스트 진입점을 먼저 맞춘다. 반복 작업은 측정 결과를 근거로 줄인다. |

F2의 경로 기록은 다음 규칙을 따른다.

- `connect`와 `setup`은 경로 파일을 먼저, 승인 파일을 나중에 쓴다.
- 기록한 경로와 현재 카탈로그 경로가 다르면 `apply`는 사전 검사에서 중단하고 재연결을 안내한다.
- 재연결할 때 옛 경로의 관리 링크를 먼저 해제한다. 실패하면 옛 기록을 유지한다.
- `disconnect`는 기록한 경로와 현재 경로를 모두 정리한다. 새 경로를 안전하게 확인할 수 없으면 승인을 유지하고 그 경로를 알린다.
- 경로가 바뀐 승인, 미승인 상태에서 기록한 경로에 남은 관리 링크, 읽을 수 없는 경로 기록은 `PATH_CHANGED`로 표시한다.
  한 Provider의 기록 오류로 다른 Provider의 상태 조회를 막지 않는다.
- 미승인 Provider의 기록 오류는 일반 `apply`를 막지 않는다. `--skip-provider`로 지정하면 제외를 확인할 수 없으므로 막는다.
- 사용자가 이전 경로를 다른 디렉터리의 링크로 바꿨고 그 안에 관리 링크가 없으면 이미 해제된 것으로 본다.
- 경로 기록이 없는 구형 승인은 현재 경로로 간주하고 다음 `apply`에서 기록한다.
  업그레이드 전에 이미 바뀐 경로는 알 수 없으므로 자동으로 정리하지 못한다.
- 0.0.7이 해제하면 경로 파일만 남는다. 미승인으로 처리하되 남은 링크를 확인할 때 이 경로를 사용한다.
- 0.0.7은 경로를 기록하지 않는다. 0.0.7이 새 경로에 만든 링크는 카탈로그가 다시 바뀌면 찾을 수 없다.

**F5는 경고만 제공한다(D6).** 세대 안의 링크는 기존 해시 계산이 거부하고, 복제한 디렉터리는 별도 스킬로 노출된다.
그래서 상대경로를 되살리지 않고 끊긴 참조를 배포 전에 알린다.

- 후보 세대의 배치를 기준으로 외부 스킬의 텍스트 파일에 있는 `../` 경로를 확인한다. 경로는 그 파일의 디렉터리에서 해석한다.
- 원본에서 같은 컬렉션의 스킬을 가리키고 배포 위치에 대상이 없으면 스킬, 파일, 경로를 경고한다.
  이름이 바뀐 자기 자신을 가리키는 경로도 포함한다. 저장소의 다른 위치를 가리키는 경로는 제외한다.
  저장소 최상위에 있는 단일 스킬은 이웃 디렉터리가 스킬인지 알 수 없어 확인하지 않는다.
- 원본을 고치거나, 빠진 스킬을 추가하거나, 스크립트를 실행하지 않는다. 경고만으로 `apply`를 막지 않는다.
- 변수로 조합한 경로와 다른 디렉터리를 기준으로 쓴 경로는 찾지 못한다. 출력의 `reference_check`에 확인 범위를 표시한다.

### 공통 완료 조건

- `status` 실행 시 새 상태나 이력 파일을 만들지 않는다. 미리보기 전후에 암호문, 이력, pin, 활성 세대와 Provider 파일이 같다.
- 후보 검증 실패는 현재 배포에 영향을 주지 않는다. 저장 뒤 실패하면 완료한 단계와 재시도 대상을 구분한다.
- Source만 갱신한 경우와 로컬 편집만 한 경우를 각각 재현하고, 배포 기록에서 이전 배포 입력을 식별한다.
- 실제 Vault와 외부 저장소를 테스트에 사용하지 않는다. Git·Nix·CI에 개인 원본, 키, 이력 파일이 들어가지 않는다.

## 5. 전체 흐름과 코드 구조

점선 테두리와 `[신규]`는 이 설계로 추가한 부분이고, 나머지는 CLI 0.0.7에 있는 이름이다.

### 사용자 관점의 전체 프로세스

편집, Source 갱신, 복원은 서로 다른 입력을 바꾸지만 모두 `harness apply`를 거쳐 배포된다.

```mermaid
flowchart TD
    subgraph Edit["로컬 스킬 수정"]
        E1["harness edit"] --> E2["편집본 저장"]
    end
    subgraph Source["외부 Source 갱신"]
        S1["source check --all"] --> S2["source diff NAME SHA"]
        S2 --> S3["source pin NAME SHA"]
        S3 --> S4[("pin 이력")]
    end
    subgraph Restore["과거 Vault 복원"]
        R1["vault history"] --> R2["vault restore ID --dry-run"]
        R2 --> R3["vault restore ID"]
        R3 --> R4{"deployment_ready"}
    end

    E2 --> P["apply --dry-run"]
    S3 --> P
    R4 -->|"true 또는 unknown"| P
    R4 -->|"false"| E1

    P --> Q{"검증 통과"}
    Q -->|"아니오"| X["현재 배포 유지, 입력 수정"]
    Q -->|"예"| A["harness apply"]
    A --> V["1. Vault 저장"]
    V --> T["2. Runtime 활성화"]
    T --> D["3. 배포 기록"]
    D --> L["4. Provider 링크"]
    L --> N["5. Provider 설정"]
    V --> VH[("Vault 이력")]
    R3 --> VH
    D --> DH[("배포 기록")]

    classDef new stroke-dasharray: 5 5
    class S2,S4,R1,R2,R3,R4,D,VH,DH new
```

### 코드 구조

CLI는 입력과 출력만 맡고 `core`가 잠금, 검증, 쓰기를 처리한다. 세 이력은 변경 시점과 소유 범위가 달라 분리한다.

```mermaid
flowchart LR
    Main["main.go"] --> CLI
    subgraph CLI["cli/"]
        CL["command-lifecycle.go<br/>edit, apply"]
        CS["command-source.go<br/>status, check, pin, diff, history"]
        CV["command-vault.go [신규]<br/>history, restore, relocate"]
    end
    CL --> App["core/facade-application.go<br/>Application"]
    CS --> App
    CV --> App

    subgraph Core["core/"]
        OP["state-operation.go<br/>withState"]
        CR["config-reconcile.go<br/>reconcileWithOptions"]
        VAL["capability-validate.go<br/>validateStructure, validate"]
        SR["source-reconcile.go<br/>pinSource, sourcesProject"]
        DP["deployment-plan.go<br/>prepareDeployment"]
        DA["deployment-apply.go<br/>applyDeployment"]
        VC["vault-crypto.go<br/>seal, atomicWriteChecked"]
        RG["runtime-generation.go<br/>runtimeBuild, runtimeActivate"]
        PL["provider-link.go"]
        PN["provider-native.go"]
        VR["vault-restore.go [신규]"]
        VHI["vault-history.go [신규]"]
        SHI["source-history.go [신규]"]
        DR["deployment-record.go [신규]"]
    end

    App --> OP
    OP --> CR
    OP --> SR
    OP --> VR
    CR --> VAL
    CR --> SR
    CR --> DA
    DA --> DP
    DP --> RG
    DA --> VC
    DA --> RG
    DA --> DR
    DA --> PL
    DA --> PN
    VR --> VC
    VR --> VAL
    VR --> VHI
    VC --> VHI
    SR --> SHI

    VC --> Archive[("capability.enc")]
    VHI --> HV[("data/vault-history")]
    SHI --> HS[("data/source-history")]
    DR --> HD[("state/deployments")]
    RG --> HR[("state/runtime")]

    classDef new stroke-dasharray: 5 5
    class CV,VR,VHI,SHI,DR,HV,HS,HD new
```

### 호출 순서 · `harness apply`

Vault, Runtime, Provider는 별도의 단계다. 뒤 단계가 실패해도 앞 단계를 되돌리지 않고 완료한 단계와 재시도 대상을 보고한다.

```mermaid
sequenceDiagram
    actor U as 사용자
    participant C as cli commandApply
    participant R as reconcileWithOptions
    participant S as sourcesProject
    participant D as deploy
    participant V as lockCommit, seal
    participant H as Vault 이력 [신규]
    participant G as runtimeActivate
    participant B as 배포 기록 [신규]
    participant P as Provider 링크, 설정

    U->>C: harness apply
    C->>R: Application.Reconcile, withState로 작업 잠금
    R->>H: 쓰기 작업이면 Vault 잠금 후 미완료 기록 처리
    R->>R: keyValidate, 기준 지문 확인
    R->>R: stageCreate, materialize
    R->>R: validateStructure, catalogValidate
    R->>S: 고정된 Source를 임시 후보에 추가
    S-->>R: 캐시 또는 같은 SHA에서 가져온 트리
    R->>R: validate로 전체 관계와 계약 검증
    R->>D: 검증된 후보 전달
    D->>D: prepareDeployment로 세대 후보와 링크 충돌 확인
    D->>D: planNativeSettings로 설정 충돌 확인
    alt 검증 또는 사전 검사 실패
        D-->>U: BLOCKED, 기존 배포 유지
    else --dry-run
        D-->>U: PLANNED, 쓰기 없음
    else 실제 적용
        opt 편집본이 열려 있음
            D->>V: Vault 잠금, 편집본과 기준 지문 재확인
            opt 내용이 변경됨
                V->>H: 이전·후보 암호문과 교체 예정 기록 저장
                V->>V: 기준 지문 재확인 후 원자적 교체
                V->>H: 이력 확정
            end
            V->>V: 편집본 닫기
        end
        opt Runtime이 달라짐
            D->>G: 새 세대로 원자적 전환
        end
        D->>B: 입력이나 세대 이름이 달라졌으면 배포 기록 저장
        D->>P: 링크 조정 후 설정 쓰기
        D-->>U: 단계별 결과
    end
```

`validateStructure`나 `validate`에서 실패하면 `deploy`를 호출하지 않고 바로 오류를 반환한다. 그림에서는 같은 실패 분기로 묶었다.

### 호출 순서 · `harness source pin`

```mermaid
sequenceDiagram
    actor U as 사용자
    participant C as cli source pin
    participant P as pinSource
    participant G as sourceFetch
    participant H as pin 이력 [신규]
    participant F as Source 등록 파일

    U->>C: source pin NAME FULL_SHA
    C->>P: UpdateSource, withState로 작업 잠금
    P->>H: pin 이력 잠금, 미완료 기록 처리
    P->>F: 현재 등록 파일 읽기
    P->>G: 지정한 SHA의 선택 경로 가져오기
    G-->>P: 스크립트 실행 없이 검증한 트리
    P->>P: 트리 해시 계산, 등록 파일 재확인
    P->>P: sourceCacheSave
    P->>H: 변경 전후 선택 정보와 교체 예정 기록 저장
    alt 이력 저장 실패
        P-->>U: 기존 pin 유지
    else 저장 성공
        P->>F: 재확인 후 원자적 교체
        P->>H: 이력 확정
        P-->>U: 다음 단계로 apply --dry-run 안내
    end
```

### 호출 순서 · `harness vault restore`

```mermaid
sequenceDiagram
    actor U as 사용자
    participant C as cli vault restore [신규]
    participant R as vaultRestore [신규]
    participant H as Vault 이력 [신규]
    participant K as sopsRun
    participant V as 구조, 관계 검증
    participant A as capability.enc

    U->>C: vault restore ID
    C->>R: withState로 작업 잠금, 이력 존재 확인
    R->>R: 편집본이 닫혀 있는지 확인, Vault 잠금
    R->>H: 선택한 암호문 읽기, SHA-256 확인
    R->>K: 복호화
    R->>V: 임시 후보의 파일 구조 검사
    alt 손상, 키 불일치, 안전하지 않은 구조
        R-->>U: 차단, 파일 변경 없음
    else 구조가 안전함
        R->>V: 로컬 캐시만 사용해 관계와 계약 검사
        V-->>R: deployment_ready와 경고
        alt --dry-run
            R-->>U: PLANNED, 변경될 ID와 deployment_ready
        else 실제 복원
            R->>H: 미완료 기록 처리, 현재 파일 보존, 교체 예정 기록 저장
            R->>A: 기준 지문 재확인 후 원자적 교체
            R->>H: 새 이력 ID로 확정
            R-->>U: RESTORED, Runtime과 pin은 그대로
        end
    end
```

복원한 내용은 자동 배포하지 않는다. `deployment_ready=false`이면 `harness edit`로 수정하고,
`unknown`이면 `harness apply --dry-run`에서 Source를 확보해 다시 확인한다.
