#!/usr/bin/env bash
# 빌드 단계에서는 구조만 검사한다.
# 검증 중에는 번들에 포함된 스킬 스크립트를 실행하지 않는다.
set -euo pipefail
skill=$1
bundle=${2:-}
parser=$(dirname "$0")/metadata-validate.py
fail() {
    printf '%s\n' "$1" >&2
    exit 1
}
test -d "$skill" && test ! -L "$skill" || fail UNSAFE_PATH
test -z "$(find "$skill" ! -type d ! -type f -print -quit)" || fail UNSAFE_PATH
test -f "$skill/SKILL.md" || fail INVALID_SKILL

test -z "$(find "$skill" \( -name '.env*' -o -name '.git' -o -name 'auth.json' \
    -o -name 'credentials*' -o -name 'id_rsa*' -o -name 'id_ed25519*' \
    -o -name '*.pem' -o -name '*.key' \) -print -quit)" || fail SENSITIVE_FILE

if grep -rIEq '(/Users/[^/[:space:]]+/|/home/[^/[:space:]]+/|BEGIN ([A-Z ]+ )?PRIVATE KEY)' "$skill"; then
    fail PERSONAL_PATH_OR_SECRET
fi

# 한 파서로 머리말과 마크다운 링크를 함께 읽는다.
python3 "$parser" skill-structure "$skill" "$bundle"
