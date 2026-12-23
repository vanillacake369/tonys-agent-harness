package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestSourceDiffShowsOnlySelectedChanges(t *testing.T) {
	f := newSourceHistoryFixture(t)
	s := f.source(f.base, true)
	s.Phases["gamma"] = "mid"
	path := f.register(t, s)
	registry, err := os.ReadFile(path)
	must(t, err)

	put(t, filepath.Join(f.origin, "skills/README.md"), "changed index\n")
	f.skill(t, "delta")
	outside := f.commit(t, "outside")
	report, err := DiffSource("fixture", outside)
	must(t, err)
	if report.ContentChanged || len(report.Skills) != 0 || report.From != f.base || report.CollisionsChecked {
		t.Fatalf("unselected change reported: %+v", report)
	}

	marker := filepath.Join(temp(t), "executed")
	put(t, filepath.Join(f.origin, "skills/alpha/run.sh"), "#!/bin/sh\ntouch '"+marker+"'\n")
	must(t, os.Chmod(filepath.Join(f.origin, "skills/beta/lib.sh"), 0700))
	must(t, os.RemoveAll(filepath.Join(f.origin, "skills/gamma")))
	next := f.commit(t, "next")
	report, err = DiffSource("fixture", next)
	must(t, err)
	want := []SourceSkillChange{
		{ID: "alpha", RuntimeID: "skl-pre-alpha-fixture", Action: "modified", Files: []string{"modified run.sh"}},
		{ID: "beta", RuntimeID: "skl-post-beta-fixture", Action: "modified", Files: []string{"modified lib.sh"}},
		{ID: "gamma", RuntimeID: "skl-mid-gamma-fixture", Action: "removed", Files: []string{"removed SKILL.md"}},
	}
	if !reflect.DeepEqual(report.Skills, want) || !slices.Equal(report.Missing, []string{"skills/gamma"}) {
		t.Fatalf("diff = %+v", report)
	}
	after, err := os.ReadFile(path)
	must(t, err)
	if string(after) != string(registry) || exists(marker) || len(f.pins(t)) != 0 ||
		exists(filepath.Join(f.c.state, "source-cache")) {
		t.Fatal("diff executed a script or changed the pin, history or cache")
	}
}

func TestSourceDiffHandlesUnpinnedAndLostCommits(t *testing.T) {
	f := newSourceHistoryFixture(t)
	f.register(t, f.source("", false))
	report, err := DiffSource("fixture", f.base)
	must(t, err)
	if len(report.Skills) != 3 || report.Skills[0].Action != "added" {
		t.Fatalf("unpinned diff = %+v", report)
	}
	f.register(t, f.source(strings.Repeat("a", 40), false))
	if _, err = DiffSource("fixture", f.base); err == nil || !strings.Contains(err.Error(), "may no longer exist") {
		t.Fatalf("lost commit = %v", err)
	}
	if _, err = DiffSource("missing", f.base); err == nil {
		t.Fatal("unknown source accepted")
	}
}

func TestSourceCheckKeepsSuccessfulRows(t *testing.T) {
	c := fixtureConfig(t)
	vaultFixture{c: c}.use(t)
	t.Setenv("HOME", temp(t))
	path := filepath.Join(c.repo, legacySourceRegistryFile)
	entry := func(name, rev string) string {
		return `"` + name + `":{"url":"https://github.com/example/` + name + `","rev":"` + rev +
			`","path":"skills/` + name + `","id":"` + name + `","phases":null}`
	}
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	registry := "{" + strings.Join([]string{entry("same", a), entry("other", b), entry("new", ""), entry("down", a)},
		",") + "}"
	put(t, path, registry)
	bin := temp(t)
	put(t, filepath.Join(bin, "git"), "#!/bin/sh\ncase \"$*\" in *down*) exit 1;; esac\nprintf '"+a+"\\tHEAD\\n'\n")
	must(t, os.Chmod(filepath.Join(bin, "git"), 0700))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	report, err := CheckSources("")
	if err == nil || !strings.Contains(err.Error(), "1 of 4") {
		t.Fatalf("partial failure = %v", err)
	}
	states := map[string]string{}
	for _, row := range report.Sources {
		states[row.Name] = row.State
		if (row.Error != "") != (row.Name == "down") || row.CheckedAt == "" {
			t.Fatalf("row = %+v", row)
		}
	}
	want := map[string]string{"same": sourceSame, "other": sourceDifferent, "new": sourceUnpinned,
		"down": sourceUnknown}
	if !reflect.DeepEqual(states, want) {
		t.Fatalf("states = %v", states)
	}
	if _, err = CheckSources("new"); err != nil {
		t.Fatalf("unpinned source failed: %v", err)
	}
	assertSourceRegistryContents(t, path, registry)
}

func TestSourceDiffReportsCollisionsAndDamagedCache(t *testing.T) {
	f := newSourceHistoryFixture(t)
	f.register(t, f.source("", true))
	must(t, UpdateSource("fixture", f.base))
	f.activate(t, map[string]node{
		"skl-pre-alpha-fixture": {Kind: "skill"},
		"skl-post-beta-fixture": {Kind: "skill", Provenance: &provenance{Source: "fixture", Revision: f.base}},
	})
	report, err := DiffSource("fixture", f.base)
	must(t, err)
	if !report.CollisionsChecked || !slices.Equal(report.Collisions, []string{"skl-pre-alpha-fixture"}) {
		t.Fatalf("collisions = %+v", report)
	}
	sources, err := sourcesRead(f.c)
	must(t, err)
	put(t, filepath.Join(sourceCachePath(f.c, sources["fixture"]), "skill/alpha/SKILL.md"), "damaged")
	if _, err = DiffSource("fixture", f.base); err == nil || !strings.Contains(err.Error(), "cached copy") {
		t.Fatalf("damaged cache = %v", err)
	}
}

// 그래프만 있는 합성 세대를 활성화한다.
func (f sourceSelectionFixture) activate(t *testing.T, nodes map[string]node) {
	t.Helper()
	live := filepath.Join(f.c.runtime, "generation-1")
	must(t, privateDir(f.c.runtime))
	must(t, privateDir(live))
	data, err := json.Marshal(map[string]any{"capabilities": nodes})
	must(t, err)
	put(t, filepath.Join(live, runtimeGraphFile), string(data))
	link := filepath.Join(f.c.runtime, "skills")
	must(t, os.RemoveAll(link))
	must(t, os.Symlink(live, link))
}

func TestSourceDetailsStayUnknownWithoutProof(t *testing.T) {
	f := newSourceHistoryFixture(t)
	pinned := f.source(f.base, true)
	f.register(t, pinned)
	from := func(revision string) node {
		return node{Kind: "skill", Provenance: &provenance{Source: "fixture", Revision: revision}}
	}
	require := func(name, active, pending string) {
		t.Helper()
		report, err := ReadSourceDetails()
		must(t, err)
		if row := report.Sources[0]; row.Active != active || row.Pending != pending {
			t.Fatalf("%s = %+v %v", name, row, report.Warnings)
		}
	}
	record := deploymentRecord{SchemaVersion: 1, ID: "d000001", Generation: "generation-2",
		Archive: strings.Repeat("a", 64), Content: strings.Repeat("b", 64),
		Sources: map[string]source{"fixture": pinned}}
	write := func() {
		t.Helper()
		must(t, privateDir(deploymentRecordDir(f.c)))
		must(t, recordWrite(deploymentRecordDir(f.c), record.ID, record))
	}
	f.activate(t, map[string]node{"alpha": from(f.base), "beta": from(strings.Repeat("c", 40))})
	require("several revisions", sourceUnknown, sourceUnknown)
	f.activate(t, map[string]node{"alpha": from(f.base)})
	write()
	require("record of another generation", f.base, sourceUnknown)
	record.Generation = "generation-1"
	write()
	require("matching record", f.base, "false")
	record.Sources = map[string]source{}
	write()
	f.activate(t, map[string]node{"local": {Kind: "skill"}})
	require("pinned but not deployed", sourceNone, "true")
	put(t, filepath.Join(f.c.state, "binding"), "another checkout\n")
	require("state of another checkout", sourceUnknown, sourceUnknown)
	history, err := ReadSourceHistory("fixture", false)
	must(t, err)
	if len(history.Deployments) != 0 || len(history.Warnings) != 1 {
		t.Fatalf("history = %+v", history)
	}
	if _, err = ReadSourceHistory("removed", false); err == nil || !strings.Contains(err.Error(), "are not shown") {
		t.Fatalf("unread deployment records were hidden: %v", err)
	}
}
