package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type movedProviderFixture struct {
	c              config
	live, old, new string
}

// 이전 경로에 연결한 뒤 카탈로그 경로만 바꾼 상태를 만든다.
func newMovedProviderFixture(t *testing.T) movedProviderFixture {
	t.Helper()
	c := fixtureConfig(t)
	home := temp(t)
	t.Setenv("HOME", home)
	live := filepath.Join(c.runtime, "generation-test")
	must(t, os.MkdirAll(filepath.Join(live, "example"), 0700))
	must(t, os.Symlink(live, filepath.Join(c.runtime, "skills")))
	f := movedProviderFixture{c: c, live: live, old: filepath.Join(home, ".codex/skills"),
		new: filepath.Join(home, ".moved/skills")}
	put(t, filepath.Join(f.old, "external/SKILL.md"), "keep")
	put(t, filepath.Join(f.new, "external/SKILL.md"), "keep")
	must(t, connect(c, []string{"codex"}))
	prior := filepath.Join(filepath.Dir(c.state), "0123456789abcdef", "runtime", "skills", "other")
	must(t, os.Symlink(prior, filepath.Join(f.old, "other")))
	catalog := filepath.Join(c.repo, "provider/provider-catalog.json")
	data, err := os.ReadFile(catalog)
	must(t, err)
	put(t, catalog, strings.Replace(string(data), ".codex/skills", ".moved/skills", 1))
	return f
}

func (f movedProviderFixture) state(t *testing.T) providerStateValue {
	t.Helper()
	state, err := providerState(f.c, "codex")
	must(t, err)
	return state
}

func (f movedProviderFixture) requirePreserved(t *testing.T) {
	t.Helper()
	for _, path := range []string{
		filepath.Join(f.old, "external/SKILL.md"), filepath.Join(f.old, "other"),
		filepath.Join(f.new, "external/SKILL.md"),
	} {
		if !exists(path) {
			t.Fatalf("unmanaged entry removed: %s", path)
		}
	}
}

func TestProviderPathChangeBlocksImplicitLinks(t *testing.T) {
	f := newMovedProviderFixture(t)
	if state := f.state(t); state != providerPathChanged {
		t.Fatalf("state = %s", state)
	}
	for _, options := range []providerPlanOptions{{}, {preview: true}, {skip: []string{"codex"}}} {
		plan, err := providerPreflight(f.c, f.live, options)
		if err == nil || !strings.Contains(err.Error(), "skills path changed from .codex/skills to .moved/skills") {
			t.Fatalf("changed path was not blocked: %v", err)
		}
		if len(plan.targets) != 0 {
			t.Fatalf("changed path was planned: %+v", plan.targets)
		}
	}
	if exists(filepath.Join(f.new, "example")) {
		t.Fatal("new path was linked without approval")
	}
}

func TestProviderDisconnectReleasesApprovedPath(t *testing.T) {
	f := newMovedProviderFixture(t)
	must(t, providerDisconnect(f.c, "codex"))
	if exists(filepath.Join(f.old, "example")) || exists(providerPathFile(f.c, "codex")) {
		t.Fatal("previous managed link or its record remained")
	}
	if state := f.state(t); state != providerDisabled {
		t.Fatalf("state = %s", state)
	}
	f.requirePreserved(t)
}

func TestProviderConnectMovesApproval(t *testing.T) {
	f := newMovedProviderFixture(t)
	must(t, connect(f.c, []string{"codex"}))
	if exists(filepath.Join(f.old, "example")) || !providerOwned(f.c, filepath.Join(f.new, "example")) {
		t.Fatal("reconnect did not move the managed link")
	}
	if state := f.state(t); state != providerConnected {
		t.Fatalf("state = %s", state)
	}
	f.requirePreserved(t)
	must(t, providerDisconnect(f.c, "codex"))
	if exists(filepath.Join(f.new, "example")) {
		t.Fatal("disconnect left the moved link")
	}
}

// setup의 재승인도 이전 경로 기록을 덮어쓰기 전에 링크를 해제해야 한다.
func TestSetupApprovalReleasesPreviousPath(t *testing.T) {
	f := newMovedProviderFixture(t)
	must(t, os.Remove(providerMarker(f.c, "codex")))
	must(t, recordSetupApprovals(f.c, []SetupProvider{{Name: "codex"}}, []string{"codex"}))
	recorded, err := providerRecordedPath(f.c, "codex")
	must(t, err)
	if exists(filepath.Join(f.old, "example")) || recorded != ".moved/skills" {
		t.Fatalf("previous link survived setup; recorded=%s", recorded)
	}
	f.requirePreserved(t)
}

// 0.0.7의 해제는 승인 파일만 지우므로 남은 경로 기록으로 이전 접근을 찾아야 한다.
func TestProviderReportsLinksLeftByPreviousBinary(t *testing.T) {
	f := newMovedProviderFixture(t)
	must(t, os.Remove(providerMarker(f.c, "codex")))
	if state := f.state(t); state != providerPathChanged {
		t.Fatalf("remaining access reported as %s", state)
	}
	must(t, providerDisconnect(f.c, "codex"))
	if exists(filepath.Join(f.old, "example")) || f.state(t) != providerDisabled {
		t.Fatal("remaining access was not released")
	}
	f.requirePreserved(t)
}

func TestProviderKeepsRecordWhenPreviousPathIsUnsafe(t *testing.T) {
	f := newMovedProviderFixture(t)
	moved := f.old + "-real"
	must(t, os.Rename(f.old, moved))
	must(t, os.Symlink(moved, f.old))
	for name, run := range map[string]func() error{
		"connect":    func() error { return connect(f.c, []string{"codex"}) },
		"disconnect": func() error { return providerDisconnect(f.c, "codex") },
	} {
		if run() == nil {
			t.Fatalf("%s accepted an unsafe previous path", name)
		}
	}
	recorded, err := providerRecordedPath(f.c, "codex")
	must(t, err)
	if recorded != ".codex/skills" || !exists(filepath.Join(moved, "example")) {
		t.Fatalf("failed release changed the record: %s", recorded)
	}
}

func TestProviderMoveCoversLegacyDirectoryLink(t *testing.T) {
	f := newMovedProviderFixture(t)
	must(t, os.Remove(providerMarker(f.c, "codex")))
	must(t, os.RemoveAll(f.old))
	must(t, os.Symlink(filepath.Join(f.c.runtime, "skills"), f.old))
	if _, err := providerPreflight(f.c, f.live, providerPlanOptions{}); err == nil {
		t.Fatal("legacy directory link was ignored after the path changed")
	}
	must(t, providerDisconnect(f.c, "codex"))
	if exists(f.old) {
		t.Fatal("legacy directory link remained")
	}
}

func TestProviderAdoptsLegacyApprovalPath(t *testing.T) {
	f := newMovedProviderFixture(t)
	must(t, os.Remove(providerPathFile(f.c, "codex")))
	plan, err := providerPreflight(f.c, f.live, providerPlanOptions{})
	must(t, err)
	if exists(providerPathFile(f.c, "codex")) {
		t.Fatal("preflight wrote the path record")
	}
	must(t, providerReconcile(f.c, plan.targets))
	recorded, err := providerRecordedPath(f.c, "codex")
	must(t, err)
	marker, err := os.ReadFile(providerMarker(f.c, "codex"))
	must(t, err)
	if recorded != ".moved/skills" || string(marker) != "approved\n" {
		t.Fatalf("recorded=%q marker=%q", recorded, marker)
	}
}

// 0.0.7로 해제한 뒤 사용자가 이전 경로를 자신의 디렉터리로 바꿔도 다른 작업을 막지 않아야 한다.
func TestProviderIgnoresReplacedPreviousPath(t *testing.T) {
	f := newMovedProviderFixture(t)
	must(t, os.Remove(providerMarker(f.c, "codex")))
	must(t, os.RemoveAll(f.old))
	personal := filepath.Join(filepath.Dir(filepath.Dir(f.old)), "dotfiles")
	put(t, filepath.Join(personal, "mine/SKILL.md"), "keep")
	must(t, os.Symlink(personal, f.old))
	if state := f.state(t); state != providerDisabled {
		t.Fatalf("state = %s", state)
	}
	for _, options := range []providerPlanOptions{{}, {preview: true}, {skip: []string{"codex"}}} {
		_, err := providerPreflight(f.c, f.live, options)
		must(t, err)
	}
	must(t, connect(f.c, []string{"codex"}))
	must(t, providerDisconnect(f.c, "codex"))
	if !exists(filepath.Join(personal, "mine/SKILL.md")) || !exists(f.old) {
		t.Fatal("replaced previous path was modified")
	}
}

func TestProviderRecordErrorStaysOnItsRow(t *testing.T) {
	f := newMovedProviderFixture(t)
	put(t, providerPathFile(f.c, "codex"), "../outside\n")
	rows, err := providerStatusRows(f.c, "")
	must(t, err)
	if len(rows) < 2 || f.state(t) != providerPathChanged {
		t.Fatalf("record error hid provider states: %+v", rows)
	}
	if _, err = providerPreflight(f.c, f.live, providerPlanOptions{}); err == nil {
		t.Fatal("approved provider with an invalid record was not blocked")
	}
	must(t, os.Remove(providerMarker(f.c, "codex")))
	_, err = providerPreflight(f.c, f.live, providerPlanOptions{})
	must(t, err)
	for _, run := range []func() error{
		func() error { return connect(f.c, []string{"codex"}) },
		func() error { return providerDisconnect(f.c, "codex") },
	} {
		if err = run(); err == nil || !strings.Contains(err.Error(), "provider-codex.path") {
			t.Fatalf("record error does not name the file: %v", err)
		}
	}
}

// 0.0.7이 다른 경로에서 해제한 뒤 카탈로그가 원래 경로로 돌아온 상태다.
func TestProviderReportsLinksAfterPathReturns(t *testing.T) {
	f := newMovedProviderFixture(t)
	must(t, os.Remove(providerMarker(f.c, "codex")))
	catalog := filepath.Join(f.c.repo, "provider/provider-catalog.json")
	data, err := os.ReadFile(catalog)
	must(t, err)
	put(t, catalog, strings.Replace(string(data), ".moved/skills", ".codex/skills", 1))
	if state := f.state(t); state != providerPathChanged {
		t.Fatalf("remaining access reported as %s", state)
	}
	must(t, providerDisconnect(f.c, "codex"))
	if exists(filepath.Join(f.old, "example")) || f.state(t) != providerDisabled {
		t.Fatal("remaining access was not released")
	}
	f.requirePreserved(t)
}

func TestProviderSkipReportsUnapprovedPreviousLinks(t *testing.T) {
	f := newMovedProviderFixture(t)
	must(t, os.Remove(providerMarker(f.c, "codex")))
	plan, err := providerPreflight(f.c, f.live, providerPlanOptions{skip: []string{"codex"}})
	if err == nil || len(plan.checks) != 1 || plan.checks[0].Approved || plan.checks[0].Result != "CONFLICT" {
		t.Fatalf("remaining links were reported as skipped: %+v %v", plan.checks, err)
	}
	_, err = providerPreflight(f.c, f.live, providerPlanOptions{})
	must(t, err)
}

func TestProviderDisconnectExplainsUnsafeNewPath(t *testing.T) {
	f := newMovedProviderFixture(t)
	real := f.new + "-real"
	must(t, os.Rename(f.new, real))
	must(t, os.Symlink(real, f.new))
	err := providerDisconnect(f.c, "codex")
	if err == nil || !strings.Contains(err.Error(), "skills path .moved/skills was not released") {
		t.Fatalf("error does not name the new path: %v", err)
	}
	approved, err := providerApproved(f.c, "codex")
	must(t, err)
	if !approved || exists(filepath.Join(f.old, "example")) {
		t.Fatal("previous path must be released while the approval stays")
	}
}

// 경로를 쓰지 못하면 승인도 남기지 않아야 이후 해제가 링크 위치를 찾을 수 있다.
func TestProviderApprovalWritesPathFirst(t *testing.T) {
	f := newMovedProviderFixture(t)
	must(t, os.Remove(providerMarker(f.c, "codex")))
	must(t, os.Remove(providerPathFile(f.c, "codex")))
	must(t, os.Mkdir(providerMarker(f.c, "codex"), 0700))
	definition, err := providerDefinitionRead(f.c, "codex")
	must(t, err)
	if providerApprove(f.c, definition) == nil {
		t.Fatal("approval write unexpectedly succeeded")
	}
	recorded, err := providerRecordedPath(f.c, "codex")
	must(t, err)
	if recorded != ".moved/skills" {
		t.Fatalf("path was not written before the approval: %q", recorded)
	}
}

func TestProviderNextGuidesChangedPath(t *testing.T) {
	next := providerNext([]ProviderStatus{{Name: "codex", State: string(providerPathChanged)}}, "codex")
	if !strings.Contains(next, "provider connect codex") || !strings.Contains(next, "provider disconnect codex") {
		t.Fatalf("next = %q", next)
	}
}

func TestProviderConnectAcceptsPreviousPathAlias(t *testing.T) {
	f := newMovedProviderFixture(t)
	must(t, os.RemoveAll(f.new))
	must(t, os.Rename(f.old, f.new))
	must(t, os.Symlink(f.new, f.old))
	must(t, connect(f.c, []string{"codex"}))
	if f.state(t) != providerConnected || !providerOwned(f.c, filepath.Join(f.new, "example")) {
		t.Fatal("moved directory was not reconnected")
	}
	must(t, providerDisconnect(f.c, "codex"))
	if exists(filepath.Join(f.new, "example")) || !exists(f.old) {
		t.Fatal("disconnect must remove managed links and keep the user's alias")
	}
}

// 승인 파일 없는 구형 디렉터리 링크도 저장 전에 같은 기록 검사를 받아야 한다.
func TestProviderPreflightChecksLegacyRecord(t *testing.T) {
	f := newMovedProviderFixture(t)
	must(t, os.Remove(providerMarker(f.c, "codex")))
	must(t, os.RemoveAll(f.old))
	must(t, os.RemoveAll(f.new))
	must(t, os.Symlink(filepath.Join(f.c.runtime, "skills"), f.new))
	for _, record := range []string{".codex/skills\n", "../outside\n"} {
		put(t, providerPathFile(f.c, "codex"), record)
		if _, err := providerPreflight(f.c, f.live, providerPlanOptions{}); err == nil {
			t.Fatalf("record %q passed preflight", record)
		}
		if state := f.state(t); state != providerPathChanged {
			t.Fatalf("record %q reported as %s", record, state)
		}
	}
}
