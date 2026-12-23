package core

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReferenceScanReportsBrokenSiblings(t *testing.T) {
	bundle := temp(t)
	origin := func(id string) *provenance { return &provenance{Source: "fixture", Path: "skills/" + id} }
	nodes := map[string]node{"skl-pre-alpha-fixture": {Kind: "skill", Provenance: origin("alpha")},
		"gamma": {Kind: "skill", Provenance: origin("gamma")}, "local": {Kind: "skill"}}
	alpha := filepath.Join(bundle, "skl-pre-alpha-fixture")
	put(t, filepath.Join(alpha, "run.sh"), ". \"$(dirname \"$0\")/../beta/lib.sh\"\n../beta/lib.sh ../gamma/ok.sh")
	put(t, filepath.Join(alpha, "docs/a.md"), "See ../run.sh, ../../alpha/run.sh and ../../gamma/none.md.")
	put(t, filepath.Join(alpha, "docs/b.md"), "Outside ../../../README.md, ../../gamma/ok.sh, $DIR/${NAME}/lib.sh")
	put(t, filepath.Join(alpha, "docs/c.md"), "scripts/../lib/x.sh github.com/org/.../gamma/a.md "+
		"https://e.test/a/../../../b /usr/../../../beta/x file:../../beta/colon.sh")
	put(t, filepath.Join(alpha, "list.sh"), "PATH=../beta/bin:../delta/bin\ngo test ../beta/...\necho ../beta/a.sh...")
	put(t, filepath.Join(alpha, "nested.sh"), "references/../../beta/x.md "+
		"$DIR/scripts/../../beta/y.sh ${DIR}/../beta/z.sh")
	put(t, filepath.Join(alpha, "data.bin"), "\x00../beta/lib.sh")
	put(t, filepath.Join(bundle, "gamma/ok.sh"), "")
	put(t, filepath.Join(bundle, "local/run.sh"), "../beta/lib.sh")

	check, err := referenceScan(bundle, nodes)
	must(t, err)
	want := []BrokenReference{
		{"skl-pre-alpha-fixture", "docs/a.md", "../../alpha/run.sh"},
		{"skl-pre-alpha-fixture", "docs/a.md", "../../gamma/none.md"},
		{"skl-pre-alpha-fixture", "docs/c.md", "../../beta/colon.sh"},
		{"skl-pre-alpha-fixture", "list.sh", "../beta"},
		{"skl-pre-alpha-fixture", "list.sh", "../beta/a.sh"},
		{"skl-pre-alpha-fixture", "list.sh", "../beta/bin"},
		{"skl-pre-alpha-fixture", "list.sh", "../delta/bin"},
		{"skl-pre-alpha-fixture", "nested.sh", "../beta/z.sh"},
		{"skl-pre-alpha-fixture", "nested.sh", "references/../../beta/x.md"},
		{"skl-pre-alpha-fixture", "nested.sh", "scripts/../../beta/y.sh"},
		{"skl-pre-alpha-fixture", "run.sh", "../beta/lib.sh"},
	}
	if check.Skills != 2 || !reflect.DeepEqual(check.Broken, want) {
		t.Fatalf("check = %+v", check)
	}
	if check, err = referenceScan(bundle, map[string]node{"local": {Kind: "skill"}}); err != nil || check != nil {
		t.Fatalf("local skills were scanned: %+v, %v", check, err)
	}
}

// 끊긴 참조는 배포 전에 알리지만 배포를 막거나 원본을 고치지 않는다.
func TestBrokenReferenceWarnsWithoutBlockingApply(t *testing.T) {
	f := newDeploymentFixture(t)
	for _, command := range []string{"plan", "sync"} {
		out := captureOutput(t, func() error { return reconcile(f.c, command) })
		if !strings.Contains(out, "WARNING: skl-pre-alpha-fixture/run.sh references ../beta/lib.sh") {
			t.Fatalf("%s did not warn: %s", command, out)
		}
	}
	live, err := livePath(f.c)
	must(t, err)
	active, err := activeRuntimeRead(f.c)
	must(t, err)
	check, err := referenceScan(live, active.nodes)
	must(t, err)
	want := []BrokenReference{{"skl-pre-alpha-fixture", "run.sh", "../beta/lib.sh"}}
	if !reflect.DeepEqual(check.Broken, want) {
		t.Fatalf("check = %+v", check)
	}
	var output bytes.Buffer
	must(t, deploymentReportTo(deployment{plan: true, references: check}, false, changeSet{}, &output))
	for _, line := range []string{
		"WARNING: skl-pre-alpha-fixture/run.sh references ../beta/lib.sh", "skills=2 broken=1 (static",
	} {
		if !strings.Contains(output.String(), line) {
			t.Fatalf("missing %q in %q", line, output.String())
		}
	}
}

// 최상위 단일 스킬의 이웃은 스킬인지 알 수 없다.
func TestReferenceScanSkipsTopLevelSkill(t *testing.T) {
	bundle := temp(t)
	put(t, filepath.Join(bundle, "alpha/SKILL.md"), "../docs/a.md")
	check, err := referenceScan(bundle, map[string]node{"alpha": {Kind: "skill",
		Provenance: &provenance{Source: "fixture", Path: "alpha"}}})
	must(t, err)
	if len(check.Broken) != 0 {
		t.Fatalf("check = %+v", check)
	}
}

func captureOutput(t *testing.T, run func() error) string {
	t.Helper()
	path := filepath.Join(temp(t), "stdout")
	file, err := os.Create(path)
	must(t, err)
	previous := os.Stdout
	os.Stdout = file
	err = run()
	os.Stdout = previous
	must(t, file.Close())
	must(t, err)
	data, err := os.ReadFile(path)
	must(t, err)
	return string(data)
}
