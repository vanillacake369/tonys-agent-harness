package core

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const fixtureSelectionURL = "https://github.com/example/fixture"

var siblingReferencePattern = regexp.MustCompile(`\.\./[a-z0-9-]+/[A-Za-z0-9._-]+`)

/*
합성 Source 저장소와 원격 fetch만 대체하는 Git 대역이다.
init, rev-parse, archive는 실제 Git이 importer가 넘긴 인자 그대로 실행한다.
제품의 HTTPS 제한과 file 프로토콜 차단은 대역 안에서만 우회하며 제품 코드는 바꾸지 않는다.
*/
type sourceSelectionFixture struct {
	c      config
	git    string
	origin string
	log    string
	base   string
}

func newSourceSelectionFixture(t *testing.T) sourceSelectionFixture {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("missing git")
	}
	if exec.Command("python3", "-c", "import yaml").Run() != nil {
		t.Skip("missing PyYAML")
	}
	f := sourceSelectionFixture{c: fixtureConfig(t), git: git, origin: temp(t)}
	f.log = filepath.Join(temp(t), "git.log")
	f.run(t, "init", "-q")
	f.run(t, "config", "uploadpack.allowAnySHA1InWant", "true")
	put(t, filepath.Join(f.origin, "skills/README.md"), "collection index\n")
	f.skill(t, "alpha")
	f.skill(t, "beta")
	f.skill(t, "gamma")
	put(t, filepath.Join(f.origin, "skills/alpha/run.sh"), "#!/bin/sh\n. \"$(dirname \"$0\")/../beta/lib.sh\"\n")
	put(t, filepath.Join(f.origin, "skills/beta/lib.sh"), "fixture_helper() { :; }\n")
	f.base = f.commit(t, "base")

	const relay = `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$FIXTURE_FETCH_LOG"
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
case " $* " in
    *' fetch '*)
        dir=
        previous=
        for argument in "$@"; do
            if [ "$previous" = -C ]; then dir=$argument; fi
            previous=$argument
        done
        exec "$FIXTURE_GIT" -c protocol.file.allow=always -C "$dir" \
            fetch --no-tags --depth=1 -- "$FIXTURE_ORIGIN" "$argument"
        ;;
esac
exec "$FIXTURE_GIT" "$@"
`
	bin := temp(t)
	must(t, os.WriteFile(filepath.Join(bin, "git"), []byte(relay), 0700))
	t.Setenv("FIXTURE_FETCH_LOG", f.log)
	t.Setenv("FIXTURE_GIT", f.git)
	t.Setenv("FIXTURE_ORIGIN", f.origin)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return f
}

func (f sourceSelectionFixture) run(t *testing.T, args ...string) string {
	t.Helper()
	identity := []string{"-C", f.origin, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid",
		"-c", "commit.gpgsign=false"}
	cmd := exec.Command(f.git, append(identity, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %s: %v: %s", args[0], err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f sourceSelectionFixture) skill(t *testing.T, id string) {
	t.Helper()
	put(t, filepath.Join(f.origin, "skills", id, "SKILL.md"),
		"---\nname: "+id+"\ndescription: Synthetic "+id+" fixture.\n---\nBody of "+id+".\n")
}

func (f sourceSelectionFixture) commit(t *testing.T, message string) string {
	t.Helper()
	f.run(t, "add", "-A")
	f.run(t, "commit", "-q", "-m", message)
	return f.run(t, "rev-parse", "HEAD")
}

func (f sourceSelectionFixture) source(revision string, selected bool) source {
	return source{URL: fixtureSelectionURL, ID: "fixture", Path: "skills", Collection: true,
		SelectByPhase: selected, Revision: revision, Phases: map[string]string{"alpha": "pre", "beta": "post"}}
}

func (f sourceSelectionFixture) calls(t *testing.T, verb string) []string {
	t.Helper()
	data, err := os.ReadFile(f.log)
	if os.IsNotExist(err) {
		return nil
	}
	must(t, err)
	var calls []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.Contains(" "+line+" ", " "+verb+" ") {
			calls = append(calls, line)
		}
	}
	return calls
}

// 후보 루트에 투영한 뒤 최종 호출 ID와 ID별 출처 기록을 돌려준다.
func (f sourceSelectionFixture) project(t *testing.T, name string, s source) (string, map[string]provenance) {
	t.Helper()
	root := filepath.Join(f.c.state, name)
	must(t, os.MkdirAll(filepath.Join(root, "skill"), 0700))
	must(t, sourceProject(f.c, root, "fixture", s))
	return root, projectedProvenance(t, root)
}

func projectedProvenance(t *testing.T, root string) map[string]provenance {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "skill"))
	must(t, err)
	records := map[string]provenance{}
	for _, entry := range entries {
		data, err := readRegular(filepath.Join(root, "skill", entry.Name(), "source-provenance.json"))
		must(t, err)
		var record provenance
		must(t, json.Unmarshal(data, &record))
		records[entry.Name()] = record
	}
	return records
}

func projectedIDs(records map[string]provenance) []string {
	ids := make([]string, 0, len(records))
	for id := range records {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func TestSourceSelectionProjectsOnlyReviewedSkills(t *testing.T) {
	// 선택 2개, 미선택 1개, 컬렉션 루트 파일을 가진 합성 커밋을 준비한다.
	f := newSourceSelectionFixture(t)
	selectedIDs := []string{"skl-post-beta-fixture", "skl-pre-alpha-fixture"}

	// 같은 SHA를 컬렉션 전체와 명시 선택으로 각각 투영한다.
	wholeRoot, whole := f.project(t, "whole", f.source(f.base, false))
	root, selected := f.project(t, "selected", f.source(f.base, true))

	// 명시 선택의 최종 ID는 선택한 두 항목뿐이고 출처 기록은 전체 투영과 같다.
	if !slices.Equal(projectedIDs(whole), []string{"gamma", "skl-post-beta-fixture", "skl-pre-alpha-fixture"}) {
		t.Fatalf("whole collection projected %v", projectedIDs(whole))
	}
	if !slices.Equal(projectedIDs(selected), selectedIDs) {
		t.Fatalf("selection projected %v", projectedIDs(selected))
	}
	for _, id := range selectedIDs {
		if selected[id] != whole[id] || selected[id].Revision != f.base {
			t.Fatalf("provenance of %s changed: %+v != %+v", id, selected[id], whole[id])
		}
		if content := projectedContent(t, filepath.Join(root, "skill", id)); selected[id].Content != content {
			t.Fatalf("recorded content hash of %s is not the projected content: %s", id, selected[id].Content)
		}
	}
	alphaPath, betaPath := selected["skl-pre-alpha-fixture"].Path, selected["skl-post-beta-fixture"].Path
	if alphaPath != "skills/alpha" || betaPath != "skills/beta" {
		t.Fatalf("selected source paths changed: %+v", selected)
	}
	archives := f.calls(t, "archive")
	wholeArchived := len(archives) == 2 && strings.HasSuffix(archives[0], " "+f.base+" -- skills")
	if !wholeArchived || !strings.HasSuffix(archives[1], " "+f.base+" -- skills/alpha skills/beta") {
		t.Fatalf("selection must archive only the selected pathspecs: %q", archives)
	}
	// 전체 archive에는 루트 파일이 들어 있지만 Skill로 투영되지는 않는다.
	if exists(filepath.Join(wholeRoot, "skill", "README.md")) {
		t.Fatal("collection root file was projected as a skill")
	}
	// 대역이 받은 fetch 인자에서 제품의 프로토콜 제한과 선언한 HTTPS 주소를 확인한다.
	for _, fetch := range f.calls(t, "fetch") {
		restricted := strings.Contains(fetch, "protocol.allow=never") &&
			strings.Contains(fetch, "protocol.file.allow=never") &&
			strings.HasSuffix(fetch, " -- "+fixtureSelectionURL+" "+f.base)
		if !restricted {
			t.Fatalf("importer relaxed the fetch restrictions: %q", fetch)
		}
	}
}

// 출처 기록을 뺀 투영 디렉터리의 내용 해시를 기록과 독립적으로 계산한다.
func projectedContent(t *testing.T, skill string) string {
	t.Helper()
	copied := filepath.Join(temp(t), "skill")
	must(t, copyTree(skill, copied))
	must(t, os.Remove(filepath.Join(copied, "source-provenance.json")))
	content, err := digest(copied)
	must(t, err)
	return content
}

func TestSourceSelectionExcludesSkillAddedByNextCommit(t *testing.T) {
	// 현 pin을 투영한 뒤 미선택 Skill 하나를 추가한 합성 차기 커밋을 만든다.
	f := newSourceSelectionFixture(t)
	_, before := f.project(t, "before", f.source(f.base, true))
	f.skill(t, "delta")
	next := f.commit(t, "next")

	// 차기 커밋을 컬렉션 전체와 명시 선택으로 투영한다.
	_, whole := f.project(t, "whole-next", f.source(next, false))
	_, after := f.project(t, "selected-next", f.source(next, true))

	// 전체 가져오기에만 새 Skill이 유입되고 선택한 항목의 경로와 내용 해시는 유지된다.
	if _, imported := whole["delta"]; !imported || len(whole) != 4 {
		t.Fatalf("whole collection should import the new skill: %v", projectedIDs(whole))
	}
	if !slices.Equal(projectedIDs(after), projectedIDs(before)) {
		t.Fatalf("next commit changed the selected IDs: %v", projectedIDs(after))
	}
	for id, record := range before {
		got := after[id]
		if got.Path != record.Path || got.Content != record.Content || got.Revision != next {
			t.Fatalf("selected skill %s changed across pins: %+v -> %+v", id, record, got)
		}
	}
}

func TestSourceSelectionRequiresRereviewedDigest(t *testing.T) {
	// 루트 파일까지 포함한 기존 전체 트리의 검토 해시를 구한다.
	f := newSourceSelectionFixture(t)
	wholeTree := filepath.Join(f.c.state, "whole-tree")
	must(t, sourceResolve(f.c, f.source(f.base, false), wholeTree))
	wholeDigest, err := digest(wholeTree)
	must(t, err)
	stale := f.source(f.base, true)
	stale.ReviewedTree = wholeDigest

	t.Run("root file alone changes the reviewed tree", func(t *testing.T) {
		// 모든 디렉터리를 선택해 전체 트리와 루트 파일만 다르게 한다.
		all := f.source(f.base, true)
		all.Phases["gamma"] = "mid"
		all.ReviewedTree = wholeDigest
		target := filepath.Join(f.c.state, "all-selected")

		err := sourceResolve(f.c, all, target)

		// 선택한 Skill이 같아도 이전 전체 해시로는 통과하지 못한다.
		if err == nil || !strings.Contains(err.Error(), "differs from the reviewed digest") || exists(target) {
			t.Fatalf("whole-tree digest accepted for a full selection: %v", err)
		}
	})

	t.Run("cold fetch", func(t *testing.T) {
		// 선택 캐시 없이 이전 전체 해시를 그대로 둔 후보를 확인한다.
		target := filepath.Join(f.c.state, "cold")
		err := sourceResolve(f.c, stale, target)

		// 선택 트리를 실제로 가져온 뒤 검토 해시 불일치로 거부한다.
		if err == nil || !strings.Contains(err.Error(), "differs from the reviewed digest") || exists(target) {
			t.Fatalf("stale digest accepted on cold fetch: %v", err)
		}
		if exists(sourceCachePath(f.c, stale)) {
			t.Fatal("rejected selection was cached")
		}
	})

	t.Run("warm cache", func(t *testing.T) {
		// 올바른 선택 트리와 그 캐시 해시를 공급하고 검토 해시만 이전 값으로 둔다.
		tree := filepath.Join(f.c.state, "selected-tree")
		must(t, sourceFetch(f.c, f.source(f.base, true), tree))
		must(t, sourceCacheSave(f.c, f.source(f.base, true), tree))
		fetches := len(f.calls(t, "fetch"))
		target := filepath.Join(f.c.state, "warm")

		err := sourceResolve(f.c, stale, target)

		// 캐시 자체는 온전해도 검토하지 않은 범위이므로 원격 조회 없이 거부한다.
		if err == nil || !strings.Contains(err.Error(), "differs from the reviewed digest") || exists(target) {
			t.Fatalf("stale digest accepted on warm cache: %v", err)
		}
		if len(f.calls(t, "fetch")) != fetches {
			t.Fatal("warm resolution fetched again")
		}
	})
}

func TestSourceSelectionRepinReviewsSelectedTree(t *testing.T) {
	// 이전 전체 해시가 남은 레지스트리와 빈 선택 캐시를 준비한다.
	f := newSourceSelectionFixture(t)
	wholeTree := filepath.Join(f.c.state, "whole-tree")
	must(t, sourceResolve(f.c, f.source(f.base, false), wholeTree))
	wholeDigest, err := digest(wholeTree)
	must(t, err)
	stale := f.source(f.base, true)
	stale.ReviewedTree = wholeDigest
	entry, err := json.Marshal(map[string]source{"fixture": stale})
	must(t, err)
	put(t, filepath.Join(f.c.repo, legacySourceRegistryFile), string(entry))
	cache := sourceCachePath(f.c, stale)
	if exists(cache) {
		t.Fatal("selection cache exists before the pin")
	}
	fetches := len(f.calls(t, "fetch"))

	// 같은 SHA로 다시 pin한다.
	must(t, pinSource(f.c, []string{"fixture", f.base}))

	// 선택 트리를 다시 가져와 캐시에 저장하고 검토 해시를 그 값으로 교체한다.
	pins, err := sourcesRead(f.c)
	must(t, err)
	pinned := pins["fixture"]
	if len(f.calls(t, "fetch")) != fetches+1 || !exists(cache) {
		t.Fatal("pin did not fetch and cache the selected tree")
	}
	cached, err := sourceCacheDigest(cache)
	must(t, err)
	if pinned.ReviewedTree == wholeDigest || pinned.ReviewedTree != cached || pinned.Revision != f.base {
		t.Fatalf("pin did not review the selected tree: %+v", pinned)
	}
	root := filepath.Join(f.c.state, "repinned")
	must(t, os.MkdirAll(filepath.Join(root, "skill"), 0700))
	_, err = sourcesProject(f.c, root)
	must(t, err)
	ids := projectedIDs(projectedProvenance(t, root))
	if !slices.Equal(ids, []string{"skl-post-beta-fixture", "skl-pre-alpha-fixture"}) {
		t.Fatalf("repinned selection projected %v", ids)
	}
	if len(f.calls(t, "fetch")) != fetches+1 {
		t.Fatal("projection after the pin fetched again instead of using the reviewed cache")
	}
}

func TestSourceSelectionFailureKeepsCandidate(t *testing.T) {
	f := newSourceSelectionFixture(t)

	t.Run("missing selected path", func(t *testing.T) {
		// 고정 커밋에 없는 디렉터리를 선택 목록에 넣는다.
		s := f.source(f.base, true)
		s.Phases["missing"] = "mid"
		root := filepath.Join(f.c.state, "missing")
		must(t, os.MkdirAll(filepath.Join(root, "skill"), 0700))

		err := sourceProject(f.c, root, "fixture", s)

		// 전체 가져오기로 대체하지 않고 후보를 비운 채 실패한다.
		if err == nil || !strings.Contains(err.Error(), "selected source path") {
			t.Fatalf("missing selection accepted: %v", err)
		}
		if len(projectedProvenance(t, root)) != 0 {
			t.Fatal("failed selection projected skills")
		}
		archives := f.calls(t, "archive")
		if len(archives) != 1 || strings.HasSuffix(archives[0], " -- skills") {
			t.Fatalf("missing selection fell back to the whole collection: %q", archives)
		}
	})

	t.Run("ID collision", func(t *testing.T) {
		// 두 번째로 투영되는 선택 항목의 호출 ID와 같은 로컬 Skill을 후보에 둔다.
		root := filepath.Join(f.c.state, "existing-local")
		local := filepath.Join(root, "skill", "skl-post-beta-fixture", "SKILL.md")
		put(t, local, "local edit")

		err := sourceProject(f.c, root, "fixture", f.source(f.base, true))

		// 로컬 파일을 덮어쓰지 않고 실패한다. 먼저 투영된 항목이 남은 후보의 폐기는 배포 단계가 맡는다.
		if err == nil || !strings.Contains(err.Error(), "source ID collision: skl-post-beta-fixture") {
			t.Fatalf("selected ID collision accepted: %v", err)
		}
		body, readErr := readRegular(local)
		must(t, readErr)
		if string(body) != "local edit" {
			t.Fatal("collision changed the local skill")
		}
	})
}

/*
선택 경로 누락과 ID 충돌은 후보 단계에서 실패한다.
이미 적용한 Vault 암호문과 활성 세대는 그대로 두고, 편집 중인 작업 공간도 지우지 않는다.
*/
func TestSourceSelectionFailureKeepsActiveStateIntegration(t *testing.T) {
	integrationOnly(t)
	for _, tool := range []string{"age-keygen", "sops"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("missing " + tool)
		}
	}

	// 선택한 두 항목을 적용해 활성 세대를 만든다.
	f := newSourceSelectionFixture(t)
	c := f.c
	must(t, os.Remove(c.key))
	c.key = filepath.Join(c.state, "test-keys", "age.key")
	must(t, keyGenerate(c))
	fixtureTree(t, c.workspace)
	must(t, writeWorkspaceBase(c, "absent"))
	register := func(t *testing.T, s source) {
		t.Helper()
		entry, err := json.Marshal(map[string]source{"fixture": s})
		must(t, err)
		put(t, filepath.Join(c.repo, legacySourceRegistryFile), string(entry))
	}
	register(t, f.source(f.base, true))
	must(t, reconcile(c, "sync"))
	active := readActiveState(t, c)
	for _, id := range []string{"skl-post-beta-fixture", "skl-pre-alpha-fixture"} {
		if !slices.Contains(active.entries, id) {
			t.Fatalf("initial apply did not activate %s: %v", id, active.entries)
		}
	}

	t.Run("missing selected path", func(t *testing.T) {
		// 고정 커밋에 없는 디렉터리를 선택한 레지스트리로 바꾼다.
		s := f.source(f.base, true)
		s.Phases["missing"] = "mid"
		register(t, s)

		err := reconcile(c, "sync")

		// 후보가 실패하고 암호문과 활성 세대는 적용 전과 같다.
		if err == nil || !strings.Contains(err.Error(), "source fixture projection failed") {
			t.Fatalf("missing selection was applied: %v", err)
		}
		if got := readActiveState(t, c); !got.equal(active) {
			t.Fatalf("failed candidate changed the active state: %+v", got.entries)
		}
	})

	t.Run("ID collision", func(t *testing.T) {
		// 유효한 선택으로 되돌린 뒤 작업 공간에 같은 호출 ID의 로컬 Skill을 둔다.
		register(t, f.source(f.base, true))
		must(t, reconcileWithOptions(c, "unlock", true, ReconcileRequest{}, false))
		local := filepath.Join(c.workspace, "skill/skl-post-beta-fixture/SKILL.md")
		put(t, local, "---\nname: skl-post-beta-fixture\ndescription: Local fixture.\n---\n\n"+
			"```json composition\n{\"requires\":[],\"hints\":[]}\n```\n")

		err := reconcile(c, "sync")

		// 먼저 투영된 항목이 있어도 후보 전체를 버리고 편집본은 남긴다.
		if err == nil || !strings.Contains(err.Error(), "source ID collision: skl-post-beta-fixture") {
			t.Fatalf("colliding selection was applied: %v", err)
		}
		if got := readActiveState(t, c); !got.equal(active) {
			t.Fatalf("failed candidate changed the active state: %+v", got.entries)
		}
		if !exists(local) {
			t.Fatal("failed apply removed the edited workspace")
		}
	})
}

type activeState struct {
	live    string
	archive []byte
	content string
	entries []string
}

func readActiveState(t *testing.T, c config) activeState {
	t.Helper()
	live, err := livePath(c)
	must(t, err)
	if live == "" {
		t.Fatal("no active runtime")
	}
	archive, err := readRegular(c.archive)
	must(t, err)
	listed, err := os.ReadDir(live)
	must(t, err)
	content, err := digest(live)
	must(t, err)
	state := activeState{live: live, archive: archive, content: content}
	for _, entry := range listed {
		state.entries = append(state.entries, entry.Name())
	}
	return state
}

func (s activeState) equal(other activeState) bool {
	sameGeneration := s.live == other.live && s.content == other.content && slices.Equal(s.entries, other.entries)
	return sameGeneration && bytes.Equal(s.archive, other.archive)
}

/*
형제 Skill의 파일로 위임하는 상대경로를 원본과 투영에서 정적으로 해석한다. 스크립트는 실행하지 않는다.
투영은 디렉터리 이름만 호출 ID로 바꾸고 본문은 그대로 두므로 원본의 인접 경로는 투영에서 끊긴다.
이 대조가 달라지면 specs/capability-routing/role-review.md의 호환 결함 기록을 함께 갱신한다.
*/
func TestSourceSelectionSiblingReferenceResolvesOnlyInSource(t *testing.T) {
	// 선택한 호출자가 선택한 형제의 파일을 상대경로로 참조한다.
	f := newSourceSelectionFixture(t)
	root, _ := f.project(t, "selected", f.source(f.base, true))
	sourceCaller := filepath.Join(f.origin, "skills/alpha/run.sh")
	projectedCaller := filepath.Join(root, "skill/skl-pre-alpha-fixture/run.sh")

	// 두 위치에서 같은 참조 문자열을 해석한다.
	sourceTarget := siblingReference(t, sourceCaller)
	projectedTarget := siblingReference(t, projectedCaller)

	// 원본은 형제 파일에 도달한다. 투영은 같은 바이트가 호출 ID 경로에만 있다.
	want, err := readRegular(sourceTarget)
	must(t, err)
	if exists(projectedTarget) {
		t.Fatalf("projection now resolves the upstream sibling path: %s", projectedTarget)
	}
	got, err := readRegular(filepath.Join(root, "skill/skl-post-beta-fixture/lib.sh"))
	must(t, err)
	if string(got) != string(want) {
		t.Fatal("projected sibling file differs from the source")
	}
}

func siblingReference(t *testing.T, caller string) string {
	t.Helper()
	body, err := readRegular(caller)
	must(t, err)
	reference := siblingReferencePattern.FindString(string(body))
	if reference == "" {
		t.Fatalf("no sibling reference in %s", filepath.Base(caller))
	}
	return filepath.Join(filepath.Dir(caller), reference)
}

/*
외부 스킬을 참조하는 원본도 네트워크와 Source 없이 열어 고칠 수 있어야 한다.
배포와 저장은 전체 그래프를 계속 요구한다.
*/
func TestExternalReferenceCanBeReopenedAndRepaired(t *testing.T) {
	integrationOnly(t)
	for _, name := range []string{"sops", "age-keygen"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip("missing " + name)
		}
	}
	f := newSourceSelectionFixture(t)
	c := f.c
	t.Setenv("HOME", temp(t))
	must(t, os.Remove(c.key))
	c.key = filepath.Join(filepath.Dir(c.repo), "keys", "age.key")
	must(t, keyGenerate(c))
	registry, err := json.Marshal(map[string]source{"fixture": f.source(f.base, true)})
	must(t, err)
	put(t, filepath.Join(c.repo, "source/registry-sources.json"), string(registry))
	must(t, emptyTree(c.workspace))
	agent := filepath.Join(c.workspace, "agent/reviewer.md")
	write := func(reference string) {
		t.Helper()
		put(t, agent, "# Fixture\n\n```json composition\n{\"requires\":[\""+reference+"\"],\"hints\":[]}\n```\n")
	}
	write("skl-pre-alpha-fixture")
	must(t, writeWorkspaceBase(c, "absent"))
	must(t, reconcile(c, "sync"))
	active := readActiveState(t, c)

	fetched := len(f.calls(t, "fetch"))
	must(t, reconcile(c, "unlock"))
	if got := len(f.calls(t, "fetch")); got != fetched {
		t.Fatalf("opening the workspace fetched a source: %d -> %d", fetched, got)
	}
	for _, invalid := range []string{"skl-pre-missing-fixture", "reviewer"} {
		write(invalid)
		for _, command := range []string{"sync", "lock"} {
			if reconcile(c, command) == nil {
				t.Fatalf("%s accepted reference %s", command, invalid)
			}
		}
		if !exists(agent) || !readActiveState(t, c).equal(active) {
			t.Fatal("rejected candidate changed the workspace or active state")
		}
	}
	write("skl-post-beta-fixture")
	must(t, reconcile(c, "sync"))
	must(t, reconcile(c, "unlock"))
	must(t, reconcile(c, "lock"))
	if exists(c.workspace) {
		t.Fatal("valid external reference could not be saved")
	}
}
