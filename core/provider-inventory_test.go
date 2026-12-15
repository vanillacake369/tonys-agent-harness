package core

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Provider 디렉터리 아래 모든 항목의 종류와 링크 대상을 기록해 조회 전후를 비교한다.
func providerTreeSnapshot(t *testing.T, root string) []string {
	t.Helper()
	var rows []string
	must(t, filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target, _ := os.Readlink(path)
		rows = append(rows, path+" "+entry.Type().String()+" "+target)
		return nil
	}))
	return rows
}

func TestProviderInventoryCountsLinksWithoutChangingThem(t *testing.T) {
	// 관리 링크 하나, 비관리 디렉터리 하나, 끊어진 비관리 링크 하나를 가진 Provider를 준비한다.
	c := fixtureConfig(t)
	home := temp(t)
	t.Setenv("HOME", home)
	live := filepath.Join(c.runtime, "generation-test")
	must(t, os.MkdirAll(filepath.Join(live, "first"), 0700))
	must(t, os.Symlink(live, filepath.Join(c.runtime, "skills")))
	must(t, connect(c, []string{"codex"}))
	link, err := providerLink(c, "codex")
	must(t, err)
	put(t, filepath.Join(link, "external", "SKILL.md"), "keep")
	gone := filepath.Join(home, "synthetic-removed-target")
	must(t, os.Symlink(gone, filepath.Join(link, "orphan")))
	before := providerTreeSnapshot(t, home)
	stateBefore := providerTreeSnapshot(t, c.state)

	// 연결된 Provider 하나의 인벤토리를 조회한다.
	report, err := providerInventoryReport(c, "codex")
	must(t, err)

	// 상태는 CONNECTED로 유지하고 건수와 끊어진 항목 이름을 보고한다.
	if report.SchemaVersion != 1 || len(report.Providers) != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if report.Runtime != (RuntimeSummary{Generation: "generation-test", Capabilities: 1}) {
		t.Fatalf("unexpected runtime summary: %+v", report.Runtime)
	}
	row := report.Providers[0]
	counted := row.Links.Managed == 1 && row.Links.Unmanaged == 2 && row.Links.Dangling == 1
	if row.Name != "codex" || row.State != "CONNECTED" || !counted {
		t.Fatalf("unexpected inventory: %+v", row)
	}
	want := []ProviderDanglingLink{{Name: "orphan", Target: gone}}
	if !slices.Equal(row.Links.DanglingEntries, want) {
		t.Fatalf("unexpected dangling entries: %+v", row.Links.DanglingEntries)
	}

	// 조회는 Provider 디렉터리와 Harness 상태를 그대로 둔다.
	providerKept := slices.Equal(before, providerTreeSnapshot(t, home))
	stateKept := slices.Equal(stateBefore, providerTreeSnapshot(t, c.state))
	if !providerKept || !stateKept {
		t.Fatal("inventory changed provider or harness state")
	}
}

func TestProviderInventoryBeforeFirstApply(t *testing.T) {
	// 상태 디렉터리와 Provider 디렉터리가 모두 없는 최초 설치 전 환경을 준비한다.
	c := fixtureConfig(t)
	must(t, os.RemoveAll(c.state))
	home := temp(t)
	t.Setenv("HOME", home)

	// 전체 Provider 인벤토리를 조회한다.
	report, err := providerInventoryReport(c, "")
	must(t, err)

	// 세대 없음과 0건을 보고하고 아무 상태도 만들지 않는다.
	if report.Runtime != (RuntimeSummary{}) || len(report.Providers) != 3 {
		t.Fatalf("unexpected report: %+v", report)
	}
	for _, row := range report.Providers {
		empty := row.Links.Managed == 0 && row.Links.Unmanaged == 0 && len(row.Links.DanglingEntries) == 0
		if row.State != "DISABLED" || !empty || row.Links.DanglingEntries == nil {
			t.Fatalf("unexpected inventory: %+v", row)
		}
	}
	entries, err := os.ReadDir(home)
	must(t, err)
	if exists(c.state) || len(entries) != 0 {
		t.Fatal("inventory created state")
	}
}

func TestProviderInventoryCountsLegacyDirectoryLinkAsManaged(t *testing.T) {
	// Provider 디렉터리 전체가 Runtime을 가리키는 구형 연결을 준비한다.
	c := fixtureConfig(t)
	t.Setenv("HOME", temp(t))
	live := filepath.Join(c.runtime, "generation-test")
	must(t, os.MkdirAll(filepath.Join(live, "first"), 0700))
	must(t, os.MkdirAll(filepath.Join(live, "second"), 0700))
	must(t, os.Symlink(live, filepath.Join(c.runtime, "skills")))
	link, err := providerLink(c, "codex")
	must(t, err)
	must(t, os.MkdirAll(filepath.Dir(link), 0700))
	must(t, os.Symlink(filepath.Join(c.runtime, "skills"), link))

	// 인벤토리를 조회한다.
	report, err := providerInventoryReport(c, "codex")
	must(t, err)

	// Runtime의 모든 항목을 관리 대상으로 센다.
	links := report.Providers[0].Links
	counted := links.Managed == 2 && links.Unmanaged == 0 && links.Dangling == 0
	if report.Providers[0].State != "CONNECTED" || !counted {
		t.Fatalf("unexpected legacy inventory: %+v", report.Providers[0])
	}
}

func TestProviderInventoryReportsUnresolvableLinksAsDangling(t *testing.T) {
	// 순환 링크, 파일을 지나가는 링크, 숨김 파일을 가진 연결된 Provider를 준비한다.
	c := fixtureConfig(t)
	home := temp(t)
	t.Setenv("HOME", home)
	live := filepath.Join(c.runtime, "generation-test")
	must(t, os.MkdirAll(filepath.Join(live, "first"), 0700))
	must(t, os.Symlink(live, filepath.Join(c.runtime, "skills")))
	must(t, connect(c, []string{"codex"}))
	link, err := providerLink(c, "codex")
	must(t, err)
	must(t, os.Symlink("loop", filepath.Join(link, "loop")))
	put(t, filepath.Join(home, "plain-file"), "fixture")
	must(t, os.Symlink(filepath.Join(home, "plain-file", "child"), filepath.Join(link, "through-file")))
	put(t, filepath.Join(link, ".DS_Store"), "fixture")
	locked := filepath.Join(home, "locked")
	put(t, filepath.Join(locked, "inside"), "fixture")
	must(t, os.Symlink(filepath.Join(locked, "inside"), filepath.Join(link, "denied")))
	must(t, os.Chmod(locked, 0000))
	t.Cleanup(func() { must(t, os.Chmod(locked, 0700)) })

	// 인벤토리를 조회한다.
	report, err := providerInventoryReport(c, "codex")
	must(t, err)

	// 오류 없이 세 링크를 끊어진 항목으로 보고하고 숨김 파일은 세지 않는다.
	links := report.Providers[0].Links
	counted := links.Managed == 1 && links.Unmanaged == 3 && links.Dangling == 3
	if report.Providers[0].State != "CONNECTED" || !counted {
		t.Fatalf("unexpected inventory: %+v", report.Providers[0])
	}
	want := []ProviderDanglingLink{
		{Name: "denied", Target: filepath.Join(locked, "inside")},
		{Name: "loop", Target: "loop"},
		{Name: "through-file", Target: filepath.Join(home, "plain-file", "child")},
	}
	if !slices.Equal(links.DanglingEntries, want) {
		t.Fatalf("unexpected dangling entries: %+v", links.DanglingEntries)
	}
}

func TestProviderInventoryKeepsRowsWhenRuntimeLinkIsUnmanaged(t *testing.T) {
	// 승인된 Provider가 있고 Runtime의 skills가 링크가 아닌 실제 디렉터리인 비정상 상태를 준비한다.
	c := fixtureConfig(t)
	t.Setenv("HOME", temp(t))
	must(t, os.MkdirAll(filepath.Join(c.runtime, "skills"), 0700))
	put(t, providerMarker(c, "codex"), "approved\n")
	link, err := providerLink(c, "codex")
	must(t, err)
	put(t, filepath.Join(link, "external", "SKILL.md"), "keep")

	// 인벤토리를 조회한다.
	report, err := providerInventoryReport(c, "codex")
	must(t, err)

	// 기본 상태 조회처럼 BLOCKED를 보고하고, 세대 없이 항목 건수는 유지한다.
	row := report.Providers[0]
	if report.Runtime != (RuntimeSummary{}) || row.State != "BLOCKED" || row.Links.Unmanaged != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
}

func TestProviderInventoryLegacyLinkWithoutRuntime(t *testing.T) {
	// 구형 전체 디렉터리 연결만 남고 활성 Runtime이 사라진 상태를 준비한다.
	c := fixtureConfig(t)
	t.Setenv("HOME", temp(t))
	must(t, privateDir(c.runtime))
	link, err := providerLink(c, "codex")
	must(t, err)
	must(t, os.MkdirAll(filepath.Dir(link), 0700))
	must(t, os.Symlink(filepath.Join(c.runtime, "skills"), link))

	// 인벤토리를 조회한다.
	report, err := providerInventoryReport(c, "codex")
	must(t, err)

	// 기본 상태 조회와 같은 BLOCKED를 보고하고 항목은 세지 않는다.
	row := report.Providers[0]
	if row.State != "BLOCKED" || row.Links.Managed != 0 || row.Links.Dangling != 0 {
		t.Fatalf("unexpected inventory: %+v", row)
	}
}
