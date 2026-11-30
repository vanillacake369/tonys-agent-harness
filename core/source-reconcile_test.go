package core

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSourcePinAndCollision(t *testing.T) {
	c := fixtureConfig(t)
	fixtureTree(t, c.workspace)
	var s = source{URL: "https://github.com/example/fixture", ID: "fixture",
		Path: "skills/fixture", Revision: strings.Repeat("a", 40)}
	if !s.valid() {
		t.Fatal("valid pin rejected")
	}
	s.Phases = map[string]string{"fixture": "pre"}
	target := filepath.Join(c.workspace, "skill", "skl-pre-fixture-fixture", "SKILL.md")
	put(t, target, "local edit")
	if err := sourceProject(c, c.workspace, "fixture", s); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("expected source collision, got %v", err)
	}
	b, err := readRegular(target)
	must(t, err)
	if string(b) != "local edit" {
		t.Fatal("source changed local file")
	}
}

func TestSourceGitAddsGitHubCredentialFallbackWithoutGlobalSetup(t *testing.T) {
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nexit 0\n"), 0700))
	t.Setenv("PATH", bin)
	options := sourceGitOptions()
	if !slices.Contains(options, "credential.helper=!gh auth git-credential") {
		t.Fatal("gh credential fallback was not configured for Git")
	}

	empty := t.TempDir()
	t.Setenv("PATH", empty)
	options = sourceGitOptions()
	if slices.Contains(options, "credential.helper=!gh auth git-credential") {
		t.Fatal("GitHub fallback requires gh on PATH")
	}
}

func TestSourceCacheOfflineAndTamper(t *testing.T) {
	c := fixtureConfig(t)
	var s = source{URL: "https://github.com/example/fixture", ID: "fixture", Path: "skills/fixture",
		Revision: strings.Repeat("a", 40)}
	var tree = filepath.Join(c.state, "fixture")
	put(t, filepath.Join(tree, "SKILL.md"), "fixture")
	must(t, sourceCacheSave(c, s, tree))
	var output = filepath.Join(c.state, "output")
	must(t, sourceResolve(c, s, output))
	got, err := readRegular(filepath.Join(output, "SKILL.md"))
	must(t, err)
	if string(got) != "fixture" {
		t.Fatal("cache did not resolve exact content")
	}
	put(t, filepath.Join(sourceCachePath(c, s), "skill/SKILL.md"), "modified")
	if sourceResolve(c, s, filepath.Join(c.state, "unsafe")) == nil {
		t.Fatal("cache tampering accepted")
	}
}

func TestSourceFetchReportsMissingSelectedPath(t *testing.T) {
	c := fixtureConfig(t)
	bin := t.TempDir()
	script := "#!/bin/sh\ncase \" $* \" in\n" +
		" *' rev-parse '*) printf '%s\\n' " + strings.Repeat("a", 40) + ";;\n" +
		" *' archive '*) exit 1;;\nesac\n"
	must(t, os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	s := source{URL: "https://github.com/example/fixture", ID: "fixture",
		Path: "skills/fixture", Revision: strings.Repeat("a", 40)}
	err := sourceFetch(c, s, filepath.Join(c.state, "target"))
	if err == nil || !strings.Contains(err.Error(), "selected source path") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSourceCollectionProjectsEachSkillAndRejectsCollision(t *testing.T) {
	c := fixtureConfig(t)
	if exec.Command("python3", "-c", "import yaml").Run() != nil {
		t.Skip("missing PyYAML")
	}
	parser, err := os.ReadFile("metadata-validate.py")
	must(t, err)
	put(t, filepath.Join(c.repo, "core/metadata-validate.py"), string(parser))
	s := source{URL: "https://github.com/example/fixture", ID: "fixture", Path: "skills",
		Collection: true, Phases: map[string]string{"first": "pre", "second": "post"},
		Revision: strings.Repeat("a", 40)}
	tree := filepath.Join(c.state, "collection")
	put(t, filepath.Join(tree, "README.md"), "index")
	put(t, filepath.Join(tree, "first", "SKILL.md"),
		"---\nname: 'first' # 주석 유지\ndescription: fixture\n---\nname: first\n")
	put(t, filepath.Join(tree, "second", "SKILL.md"), "---\nname: second\ndescription: fixture\n---\nbody\n")
	must(t, sourceCacheSave(c, s, tree))
	root := filepath.Join(c.state, "candidate")
	must(t, os.MkdirAll(filepath.Join(root, "skill"), 0700))
	must(t, sourceProject(c, root, "fixture", s))
	for _, id := range []string{"skl-pre-first-fixture", "skl-post-second-fixture"} {
		doc, err := readRegular(filepath.Join(root, "skill", id, "SKILL.md"))
		must(t, err)
		if !strings.Contains(string(doc), "name: "+id) {
			t.Fatalf("missing imported name %s in %q", id, doc)
		}
	}
	doc, err := readRegular(filepath.Join(root, "skill", "skl-pre-first-fixture", "SKILL.md"))
	must(t, err)
	if string(doc) != "---\nname: skl-pre-first-fixture # 주석 유지\ndescription: fixture\n---\nname: first\n" {
		t.Fatalf("unrelated skill content changed: %q", doc)
	}
	raw, err := readRegular(filepath.Join(sourceCachePath(c, s), "skill", "first", "SKILL.md"))
	must(t, err)
	if !strings.Contains(string(raw), "name: 'first' # 주석 유지") {
		t.Fatal("import mutated the source cache")
	}
	if sourceProject(c, root, "fixture", s) == nil {
		t.Fatal("collision accepted")
	}
	delete(s.Phases, "first")
	legacyRoot := filepath.Join(c.state, "legacy-candidate")
	must(t, os.MkdirAll(filepath.Join(legacyRoot, "skill"), 0700))
	must(t, sourceProject(c, legacyRoot, "fixture", s))
	for _, id := range []string{"first", "skl-post-second-fixture"} {
		if !exists(filepath.Join(legacyRoot, "skill", id, "SKILL.md")) {
			t.Fatalf("missing imported skill %s", id)
		}
	}
	legacyDoc, err := readRegular(filepath.Join(legacyRoot, "skill", "first", "SKILL.md"))
	must(t, err)
	if !strings.Contains(string(legacyDoc), "name: first") {
		t.Fatalf("legacy skill name changed: %q", legacyDoc)
	}
	err = sourceProject(c, legacyRoot, "fixture", s)
	if err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("legacy skill collision accepted: %v", err)
	}
}

func TestSourceSelectedCollectionLimitsArchiveAndSeparatesCache(t *testing.T) {
	c := fixtureConfig(t)
	s := source{URL: "https://github.com/example/fixture", ID: "fixture", Path: "skills",
		Collection: true, SelectByPhase: true, Revision: strings.Repeat("a", 40),
		Phases: map[string]string{"zeta": "post", "alpha": "pre"}}
	if !s.validSelection() || !slices.Equal(s.archivePaths(), []string{"skills/alpha", "skills/zeta"}) {
		t.Fatal("archive must select only configured paths in stable order")
	}
	cache := sourceCachePath(c, s)
	s.Phases["alpha"] = "mid"
	if sourceCachePath(c, s) != cache {
		t.Fatal("phase change must reuse the selected upstream bytes")
	}
	delete(s.Phases, "alpha")
	if sourceCachePath(c, s) == cache {
		t.Fatal("different selected paths reused the same cache")
	}
	s.Phases["../other"] = "pre"
	if s.validSelection() {
		t.Fatal("unsafe selection accepted")
	}
}

func TestSourceCachePruneRetainsPinnedAndPlansBeforeDelete(t *testing.T) {
	c := fixtureConfig(t)
	current := source{URL: "https://github.com/example/current", ID: "current", Path: "skills/current",
		Revision: strings.Repeat("a", 40)}
	stale := source{URL: "https://github.com/example/stale", ID: "stale", Path: "skills/stale",
		Revision: strings.Repeat("b", 40)}
	registry, err := json.Marshal(map[string]source{"current": current})
	must(t, err)
	put(t, filepath.Join(c.repo, "source/registry-sources.json"), string(registry))
	for _, item := range []source{current, stale} {
		tree := filepath.Join(c.state, "fixture-"+item.ID)
		put(t, filepath.Join(tree, "SKILL.md"), item.ID)
		must(t, sourceCacheSave(c, item, tree))
	}

	plan, err := pruneSourceCache(c, true)
	must(t, err)
	if !plan.Plan || plan.Removed != 1 || plan.Bytes == 0 {
		t.Fatalf("unexpected prune plan: %+v", plan)
	}
	if !exists(sourceCachePath(c, current)) || !exists(sourceCachePath(c, stale)) {
		t.Fatal("dry-run changed source caches")
	}

	result, err := pruneSourceCache(c, false)
	must(t, err)
	if result.Plan || result.Removed != 1 || result.Bytes != plan.Bytes {
		t.Fatalf("unexpected prune result: %+v", result)
	}
	if !exists(sourceCachePath(c, current)) || exists(sourceCachePath(c, stale)) {
		t.Fatal("prune did not preserve exactly the pinned cache")
	}
}

func TestSourceCachePruneRejectsUnexpectedEntry(t *testing.T) {
	c := fixtureConfig(t)
	put(t, filepath.Join(c.state, "source-cache/unexpected"), "fixture")
	if _, err := pruneSourceCache(c, false); err == nil {
		t.Fatal("unsafe source cache entry accepted")
	}
	if !exists(filepath.Join(c.state, "source-cache/unexpected")) {
		t.Fatal("rejected cache entry was removed")
	}
}

func TestReviewedSourceDigestControlsOfflineResolution(t *testing.T) {
	// 캐시된 소스 트리와 검토한 해시를 준비한다.
	c := fixtureConfig(t)
	const entry = `{"url":"https://github.com/example/fixture","id":"fixture","path":"skills/fixture",` +
		`"rev":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
	var s source
	must(t, json.Unmarshal([]byte(entry), &s))
	tree := filepath.Join(c.state, "fixture")
	put(t, filepath.Join(tree, "SKILL.md"), "fixture")
	must(t, sourceCacheSave(c, s, tree))
	content, err := digest(tree)
	must(t, err)
	reviewed := func(t *testing.T, digest string) source {
		t.Helper()
		var pinned source
		doc := strings.TrimSuffix(entry, "}") + `,"reviewed_tree_sha256":"` + digest + `"}`
		must(t, json.Unmarshal([]byte(doc), &pinned))
		return pinned
	}
	t.Run("matching digest", func(t *testing.T) {
		// 고정 값이 캐시 내용과 일치하도록 준비한다.
		pin := reviewed(t, content)
		target := filepath.Join(c.state, "offline")

		// 오프라인에서 소스를 확인한다.
		err := sourceResolve(c, pin, target)

		// 캐시와 동일한 스킬을 반환한다.
		must(t, err)
		skill, err := readRegular(filepath.Join(target, "SKILL.md"))
		must(t, err)
		if string(skill) != "fixture" {
			t.Fatalf("offline resolution returned %q", skill)
		}
	})

	t.Run("different digest", func(t *testing.T) {
		// 검토한 고정 값이 다른 내용을 가리키도록 준비한다.
		pin := reviewed(t, strings.Repeat("b", 64))
		target := filepath.Join(c.state, "unapproved")

		// 캐시에서 소스를 확인한다.
		err := sourceResolve(c, pin, target)

		// 스킬을 후보에 반영하기 전에 불일치를 거부한다.
		if err == nil || !strings.Contains(err.Error(), "differs from the reviewed digest") || exists(target) {
			t.Fatalf("mismatched source was not rejected cleanly: %v", err)
		}
	})
}

func TestVaultSkillKeepsLocalOriginIntegration(t *testing.T) {
	integrationOnly(t)

	// 별도 출처 파일이 있는 Vault 스킬을 준비한다.
	c := fixtureConfig(t)
	fixtureTree(t, c.workspace)
	dir := filepath.Join(c.workspace, "skill/local")
	put(t, filepath.Join(dir, "SKILL.md"),
		"---\nname: local\ndescription: Local fixture.\n---\n\n"+
			"```json composition\n{\"requires\":[],\"hints\":[]}\n```\n")
	put(t, filepath.Join(dir, "source-provenance.json"),
		`{"source":"fixture","revision":"old","path":"skill/local","content_sha256":"fixture"}`)

	// Vault 트리를 검증한다.
	nodes, err := validate(c, c.workspace)

	// 검증된 출처에서 소스 식별 정보를 가져온다.
	must(t, err)
	if nodes["local"].Origin != "private" || nodes["local"].Provenance != nil {
		t.Fatal("a workspace file changed the validated source identity")
	}
}
