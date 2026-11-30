#!/usr/bin/env bash
# 정적 계약과 실패 분기를 검사하는 합성 데이터이며 DAG 노드는 실행하지 않는다.
set -euo pipefail

root=${HARNESS_ROOT:-$(cd "$(dirname "$0")/.." && pwd -P)}
validator="$root/core/dag-validate.sh"
dag_skill="$root/tests/fixtures/review/capability/dag/dag-review"
manifest="$dag_skill/DAG.yaml"
schema="$dag_skill/dag-contract.schema.json"
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT

read_json() {
  python3 "$root/core/metadata-validate.py" yaml < "$manifest" > "$fixture/base.json"
}

reject() {
  local label=$1 filter=$2 expected=${3:-}
  # 계약 조건 하나를 바꾼 리뷰 DAG 사본을 준비한다.
  jq "$filter" "$fixture/base.json" > "$fixture/$label.yaml"

  # 조건을 바꾼 DAG를 검증한다.
  local status=0
  bash "$validator" "$fixture/$label.yaml" "$schema" "$root/tests/fixtures/review" > "$fixture/$label.out" 2>&1 ||
    status=$?

  # 검증이 실패하며 예상한 계약 진단을 표시한다.
  if [[ "$status" == 0 ]]; then
    printf 'DAG_NEGATIVE_FAILED=%s\n' "$label" >&2
    exit 1
  fi
  grep -q '^INVALID_DAG:' "$fixture/$label.out"
  if test -n "$expected"; then
    grep -Fq "INVALID_DAG:$expected" "$fixture/$label.out"
  fi
}

# 기존 리뷰 DAG와 스키마를 준비한다.
read_json

# 리뷰 DAG를 검증한다.
bash "$validator" "$manifest" "$schema" "$root/tests/fixtures/review" > "$fixture/valid.out"

# 검증기가 예상한 원본의 계약을 승인한다.
grep -q '^DAG_CONTRACT=PASS (review)' "$fixture/valid.out"
jq -e '.source == "capability/dag/dag-review/SKILL.md"' "$fixture/base.json" >/dev/null

# 상태를 변경하는 복구가 승인 단계를 건너뛰는 회귀를 방지한다.
reject ungated_remediation \
  '(.nodes[] | select(.id == "remediation")) |= (.approval = "none" | .on_missing_approval = null)' \
  'UNGATED_MUTATION_remediation'
# 실행에 따른 부수 효과에서 지정된 복구 담당자가 누락되는 회귀를 방지한다.
reject missing_compensation '(.nodes[] | select(.id == "remediation") | .compensation) = null'
# 노드가 존재하지 않는 선행 조건을 참조하는 회귀를 방지한다.
reject dangling_dependency '(.nodes[] | select(.id == "hypotheses") | .depends_on) = ["ghost"]'
# 재시도 경로가 실행 그래프에 순환을 만드는 회귀를 방지한다.
reject graph_cycle \
  '(.nodes[] | select(.id == "record") | .on_success) = "hypotheses" |
   (.nodes[] | select(.id == "hypotheses") | .depends_on) += ["record"]' \
  CYCLE
# 관측 가능한 증거 없이 실험이 다음 단계로 넘어가는 회귀를 방지한다.
reject missing_evidence '(.nodes[] | select(.id == "experiment") | .evidence) = []'
# 승인이 거부될 때 명시적인 종료 결과가 누락되는 회귀를 방지한다.
reject missing_approval_outcome '(.nodes[] | select(.id == "remediation") | .on_missing_approval) = null'
# 실패한 실험을 검증된 복구로 기록하는 회귀를 방지한다.
reject false_verified_failure '(.nodes[] | select(.id == "experiment") | .on_failure) = "VERIFIED"'
# 복구가 멈췄을 때 선언된 중단 결과가 누락되는 회귀를 방지한다.
reject missing_timeout_outcome 'del(.nodes[] | select(.id == "remediation") | .on_timeout)'
# 미해결 시도의 책임자가 누락되는 회귀를 방지한다.
reject missing_handoff_owner '.handoff -= ["owner"]'
# const의 타입 검사를 빠뜨려 Python이 True와 정수 1을 같다고 처리하는 회귀를 방지한다.
reject boolean_schema_version '.schema_version = true'
# 그래프 ID가 관계없는 조사 원본을 자기 출처로 기록하는 회귀를 방지한다.
reject wrong_id '.id = "fake"' SOURCE_MAPPING
reject legacy_source '.source = "skills/candidates/dag-review/SKILL.md"' PATTERN_AT_dag_source

schema="$root/core/dag-contract.schema.json"
reject dangling_skip '(.nodes[] | select(.id == "experiment")) |= (.on_skip = "ghost" | .skip_if = "missing")' \
  INVALID_SKIP_experiment
reject incomplete_skip '(.nodes[] | select(.id == "experiment") | .on_skip) = "conclusion"' \
  INCOMPLETE_SKIP_experiment
reject cyclic_skip '(.nodes[] | select(.id == "experiment")) |= (.on_skip = "intake" | .skip_if = "again")' \
  INVALID_SKIP_experiment

printf '%s\n' 'DAG_FIXTURES=PASS (1 positive contract; 15 rejected unsafe or incomplete variants)'
