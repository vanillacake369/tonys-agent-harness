package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestScaffoldSkillPreservesExistingTarget(t *testing.T) {
	app := NewApplication()
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	const id = "skl-mid-milestone-cycle-ljh-vpp"
	path, err := app.ScaffoldSkill("skill/"+id, root)
	must(t, err)
	if path != filepath.Join(root, id) {
		t.Fatalf("unexpected scaffold path: %s", path)
	}
	doc := filepath.Join(path, "SKILL.md")
	put(t, doc, "existing content")
	if _, err := app.ScaffoldSkill("skill/"+id, root); !os.IsExist(err) {
		t.Fatalf("expected collision error, got %v", err)
	}
	actual, err := os.ReadFile(doc)
	must(t, err)
	if string(actual) != "existing content" {
		t.Fatal("scaffold overwrote the existing skill")
	}
	if _, err := app.ScaffoldSkill("skill/../escape", root); err == nil {
		t.Fatal("scaffold accepted traversal")
	}
}

func TestScaffoldSkillRejectsNonconformingIDs(t *testing.T) {
	app := NewApplication()
	root := t.TempDir()
	for _, id := range []string{
		"milestone-cycle", "skl-mid-vpplab", "skl-plan-cycle-ljh", "skl-mid-cycle", "skl-mid-ljh-vpp",
		"skl-pre-runbook-vpplab", "skl-mid-runbook-pstack", "skl-post-runbook-ponytail",
	} {
		if _, err := app.ScaffoldSkill("skill/"+id, root); err == nil {
			t.Errorf("scaffold accepted %q", id)
		}
		if exists(filepath.Join(root, id)) {
			t.Errorf("scaffold created a directory for %q", id)
		}
	}
}

func TestScaffoldSkillAcceptsLJHVPPID(t *testing.T) {
	const id = "skl-mid-runbook-assessment-ljh-vpp"
	path, err := NewApplication().ScaffoldSkill("skill/"+id, t.TempDir())
	must(t, err)
	if filepath.Base(path) != id {
		t.Fatalf("unexpected scaffold path: %s", path)
	}
}

func TestScaffoldSkillKeepsIdentityOutOfSubject(t *testing.T) {
	app := NewApplication()
	root := t.TempDir()
	for _, phase := range []string{"pre", "mid", "post"} {
		for _, owner := range []string{"ljh", "ljh-vpp"} {
			id := "skl-" + phase + "-runbook-assessment-" + owner
			t.Run(id, func(t *testing.T) {
				path, err := app.ScaffoldSkill("skill/"+id, root)
				must(t, err)
				doc, err := os.ReadFile(filepath.Join(path, "SKILL.md"))
				must(t, err)
				if !strings.Contains(string(doc), "name: "+id+"\n") ||
					!strings.Contains(string(doc), "\n# Skill / Runbook Assessment\n") {
					t.Fatalf("unexpected name or title for %s", id)
				}
				ui, err := os.ReadFile(filepath.Join(path, "agents/openai.yaml"))
				must(t, err)
				if !strings.Contains(string(ui), `display_name: "Skill / Runbook Assessment"`) ||
					!strings.Contains(string(ui), "Use $"+id+" ") {
					t.Fatalf("unexpected interface for %s", id)
				}
			})
		}
	}
}

func TestScaffoldSkillRejectsIdentityAsPurpose(t *testing.T) {
	app := NewApplication()
	root := t.TempDir()
	for _, id := range []string{
		"skl-mid-skl-pre-runbook-ljh", "skl-mid-ljh-ljh", "skl-mid-ljh-vpp-ljh-vpp",
		"skl-mid-runbook-ljh-vpp-ljh", "skl-post-runbook-ljh-ljh-vpp", "skl-post-runbook-ljh-vpp-ljh-vpp",
	} {
		t.Run(id, func(t *testing.T) {
			if _, err := app.ScaffoldSkill("skill/"+id, root); err == nil {
				t.Fatalf("scaffold accepted duplicate identity in %q", id)
			}
			if exists(filepath.Join(root, id)) {
				t.Fatalf("scaffold created a directory for %q", id)
			}
		})
	}
}

func TestSkillAuthoringIntegration(t *testing.T) {
	integrationOnly(t)
	if exec.Command("python3", "-c", "import yaml").Run() != nil {
		t.Skip("missing Python with PyYAML")
	}
	for _, tool := range []string{"bash", "jq", "realpath"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("missing " + tool)
		}
	}
	root := t.TempDir()
	t.Setenv("HARNESS_REPO", "..")
	t.Setenv("HARNESS_STATE", filepath.Join(root, "unused-state"))
	app := NewApplication()
	path, err := app.ScaffoldSkill("skill/skl-pre-example-ljh", root)
	must(t, err)
	must(t, app.ValidateSkill(path))

	docPath := filepath.Join(path, "SKILL.md")
	doc, err := os.ReadFile(docPath)
	must(t, err)
	put(t, docPath, strings.ReplaceAll(string(doc), "  behavior: not-verified\n", ""))
	if err := app.ValidateSkill(path); err == nil || !strings.Contains(err.Error(), "metadata validation") {
		t.Fatalf("expected missing behavior to fail metadata validation, got %v", err)
	}
	put(t, docPath, strings.ReplaceAll(string(doc), "\"hints\": []", "\"hints\": null"))
	if err := app.ValidateSkill(path); err == nil || !strings.Contains(err.Error(), "composition") {
		t.Fatalf("expected invalid composition to fail validation, got %v", err)
	}
	if exists(filepath.Join(root, "unused-state")) {
		t.Fatal("skill authoring initialized Harness state")
	}
}

func TestSkillValidationWithoutCheckoutIntegration(t *testing.T) {
	integrationOnly(t)

	// 유효한 스킬 초안을 준비하고 Harness 체크아웃은 두지 않는다.
	root := temp(t)
	app := NewApplication()
	path, err := app.ScaffoldSkill("skill/skl-pre-fixture-ljh", root)
	must(t, err)
	t.Setenv("HARNESS_REPO", filepath.Join(root, "absent-checkout"))

	// 단독 검증기를 실행한다.
	err = app.ValidateSkill(path)

	// 내장 검증기로 초안 검증을 통과한다.
	must(t, err)
}
