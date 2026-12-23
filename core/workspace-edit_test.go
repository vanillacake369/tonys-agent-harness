package core

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestV17EditorTarget(t *testing.T) {
	c := fixtureConfig(t)
	fixtureTree(t, c.workspace)
	path, err := editorTarget(c, "agent/reviewer")
	must(t, err)
	if path != filepath.Join(c.workspace, "agent/reviewer.md") {
		t.Fatal(path)
	}
	if _, err = editorTarget(c, "skill/../fixture"); err == nil {
		t.Fatal("unsafe target accepted")
	}
}

func TestEditorFallback(t *testing.T) {
	t.Setenv("VISUAL", "/nonexistent-editor")
	t.Setenv("EDITOR", "sh")
	path, err := editorExecutable()
	must(t, err)
	if path == "" {
		t.Fatal("no fallback")
	}
}

func TestEditorSkipsMissingKindWhileValidationRejectsIt(t *testing.T) {
	root := temp(t)
	put(t, filepath.Join(root, "skill/example/SKILL.md"), "synthetic")
	ids, err := editorIDs(root)
	must(t, err)
	if len(ids) != 1 || ids[0] != "skill/example" {
		t.Fatalf("ids = %v", ids)
	}
	if _, err = nodeJobs(root); err == nil || !strings.Contains(err.Error(), "missing agent directory") {
		t.Fatalf("missing kind was not explained: %v", err)
	}
}
