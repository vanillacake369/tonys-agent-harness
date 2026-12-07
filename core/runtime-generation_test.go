package core

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeProjectsEmbeddedToolContract(t *testing.T) {
	target := t.TempDir()
	must(t, toolProject(target))
	for legacy, projected := range map[string]string{
		"git-evidence.json": "tool.json", "git-evidence.schema.json": "tool-contract.schema.json",
	} {
		want, err := os.ReadFile(filepath.Join("../contract", legacy))
		must(t, err)
		got, err := os.ReadFile(filepath.Join(target, projected))
		must(t, err)
		if !bytes.Equal(got, want) {
			t.Fatalf("projected tool contract changed bytes: %s", projected)
		}
	}
}

func TestRuntimeActivation(t *testing.T) {
	c := fixtureConfig(t)
	must(t, privateDir(c.runtime))
	root := filepath.Join(c.state, "stage-1/capability")
	must(t, os.MkdirAll(filepath.Dir(root), 0700))
	fixtureTree(t, root)
	nodes, err := validate(c, root)
	must(t, err)
	first := filepath.Join(c.state, "stage-1/bundle")
	must(t, runtimeBuild(c, root, first, nodes))
	must(t, runtimeActivate(c, first))
	old, err := livePath(c)
	must(t, err)
	second := filepath.Join(c.state, "stage-1/second")
	must(t, runtimeBuild(c, root, second, nodes))
	changes, err := runtimeDiff(old, second)
	must(t, err)
	if changes.Added != 0 || changes.Removed != 0 || changes.Modified != 0 || len(changes.Details) != 0 {
		t.Fatal("unexpected drift")
	}
	must(t, runtimeActivate(c, second))
	live, err := livePath(c)
	must(t, err)
	if live == old || exists(old) {
		t.Fatal("stale generation retained")
	}
}

func TestRuntimeBuildUsesCapabilityKind(t *testing.T) {
	c := fixtureConfig(t)
	root := filepath.Join(c.state, "stage/capability")
	must(t, os.MkdirAll(filepath.Dir(root), 0700))
	must(t, emptyTree(root))
	put(t, filepath.Join(root, "agent/reviewer.md"), "agent fixture")
	put(t, filepath.Join(root, "skill/review-agent/SKILL.md"), "skill fixture")

	target := filepath.Join(c.state, "stage/bundle")
	nodes := map[string]node{
		"review-agent": {Kind: "skill", Path: "capability/agent/review-agent/SKILL.md"},
		"reviewer":     {Kind: "agent", Path: "capability/agent/reviewer.md"},
	}
	must(t, runtimeBuild(c, root, target, nodes))

	if !exists(filepath.Join(target, "review-agent/SKILL.md")) {
		t.Fatal("skill was not projected from its capability kind")
	}
	if exists(filepath.Join(target, "reviewer.md")) {
		t.Fatal("agent document was projected into runtime")
	}
}

func TestRuntimeSkillInterfaceUsesCapabilityID(t *testing.T) {
	c := fixtureConfig(t)
	root := c.workspace
	const ui = "interface:\n  display_name: 'Skill / Meeting'\n  short_description: 'Recap weekly meetings'\n" +
		"  default_prompt: 'Use $meeting to recap the meeting.'\n" +
		"policy:\n  allow_implicit_invocation: false\n"
	const policyOnly = "policy:\n  allow_implicit_invocation: false\n"
	const description = "---\nname: meeting\ndescription: Recap the weekly engineering meeting.\n---\n\nBody\n"
	put(t, filepath.Join(root, "skill/meeting/SKILL.md"), description)
	put(t, filepath.Join(root, "skill/meeting/agents/openai.yaml"), ui)
	put(t, filepath.Join(root, "skill/imported/SKILL.md"), description)
	put(t, filepath.Join(root, "skill/imported/agents/openai.yaml"), policyOnly)
	put(t, filepath.Join(root, "skill/no-interface/SKILL.md"), description)
	target := filepath.Join(c.state, "bundle")
	must(t, runtimeBuild(c, root, target, map[string]node{
		"meeting":      {Kind: "skill"},
		"imported":     {Kind: "skill", Origin: "external"},
		"no-interface": {Kind: "skill", Origin: "external"},
	}))
	for path, want := range map[string]string{
		"meeting/agents/openai.yaml":                    strings.Replace(ui, "'Skill / Meeting'", `"meeting"`, 1),
		"meeting/SKILL.md":                              description,
		".capability/skill/meeting/agents/openai.yaml":  ui,
		".capability/skill/imported/agents/openai.yaml": policyOnly,
	} {
		data, err := os.ReadFile(filepath.Join(target, path))
		must(t, err)
		if string(data) != want {
			t.Errorf("%s: got %q, want %q", path, data, want)
		}
	}
	for _, id := range []string{"imported", "no-interface"} {
		data, err := os.ReadFile(filepath.Join(target, id, "agents/openai.yaml"))
		must(t, err)
		for _, want := range []string{
			"display_name: " + id, "short_description: Recap the weekly engineering meeting.",
			"default_prompt: Use $" + id,
		} {
			if !strings.Contains(string(data), want) {
				t.Errorf("%s interface missing %q: %s", id, want, data)
			}
		}
		if id == "imported" && !strings.Contains(string(data), "allow_implicit_invocation: false") {
			t.Fatal("projected interface lost the explicit invocation policy")
		}
	}
	if exists(filepath.Join(target, ".capability/skill/no-interface/agents/openai.yaml")) {
		t.Fatal("generated interface leaked into the source snapshot")
	}
}

func TestRuntimeActivationRepairsDanglingGeneration(t *testing.T) {
	c := fixtureConfig(t)
	must(t, privateDir(c.runtime))
	link := filepath.Join(c.runtime, "skills")
	must(t, os.Symlink(filepath.Join(c.runtime, "generation-missing"), link))
	if live, err := livePath(c); err != nil || live != "" {
		t.Fatalf("dangling runtime should be repairable: live=%q err=%v", live, err)
	}
	candidate := filepath.Join(c.state, "candidate")
	put(t, filepath.Join(candidate, "SKILL.md"), "candidate runtime")
	must(t, runtimeActivate(c, candidate))
	live, err := livePath(c)
	must(t, err)
	if live == "" || !exists(filepath.Join(live, "SKILL.md")) {
		t.Fatal("apply did not replace the dangling active link")
	}
	resolved, err := os.Readlink(link)
	must(t, err)
	if resolved != live {
		t.Fatalf("active link points to %q, want %q", resolved, live)
	}
}

// 활성 링크 교체가 차단되면 기존 Runtime과 링크를 유지한다.
// 활성화에 실패한 후보 generation은 제거되어야 한다.
func TestActivationFailurePreservesLive(t *testing.T) {
	c := fixtureConfig(t)
	must(t, privateDir(c.runtime))
	old := filepath.Join(c.runtime, "generation-old")
	must(t, os.Mkdir(old, 0700))
	must(t, os.Symlink(old, filepath.Join(c.runtime, "skills")))
	put(t, filepath.Join(c.runtime, ".next"), "existing")
	candidate := filepath.Join(c.state, "candidate")
	must(t, os.Mkdir(candidate, 0700))
	if runtimeActivate(c, candidate) == nil {
		t.Fatal("stale activation was accepted")
	}
	live, err := livePath(c)
	must(t, err)
	if live != old {
		t.Fatal("active runtime changed")
	}
	generations, err := filepath.Glob(filepath.Join(c.runtime, "generation-*"))
	must(t, err)
	if len(generations) != 1 || generations[0] != old {
		t.Fatal("failed generation retained")
	}
}

func TestRuntimeActivationRemovesStaleManagedNextLink(t *testing.T) {
	c := fixtureConfig(t)
	must(t, privateDir(c.runtime))
	old := filepath.Join(c.runtime, "generation-old")
	must(t, os.Mkdir(old, 0700))
	must(t, os.Symlink(old, filepath.Join(c.runtime, "skills")))
	orphan := filepath.Join(c.runtime, "generation-orphan")
	must(t, os.Mkdir(orphan, 0700))
	next := filepath.Join(c.runtime, ".next")
	must(t, os.Symlink(orphan, next))
	candidate := filepath.Join(c.state, "candidate")
	put(t, filepath.Join(candidate, "SKILL.md"), "candidate runtime")

	must(t, runtimeActivate(c, candidate))
	live, err := livePath(c)
	must(t, err)
	if live == "" || live == old || !exists(filepath.Join(live, "SKILL.md")) {
		t.Fatal("candidate runtime was not activated")
	}
	if exists(next) || exists(old) || exists(orphan) {
		t.Fatal("stale activation state was retained")
	}
}
