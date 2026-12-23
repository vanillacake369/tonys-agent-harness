package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// 실제 sops와 로컬 Git 대역으로 합성 Source를 배포한다.
func newDeploymentFixture(t *testing.T) sourceSelectionFixture {
	t.Helper()
	integrationOnly(t)
	for _, name := range []string{"sops", "age-keygen"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip("missing " + name)
		}
	}
	f := newSourceHistoryFixture(t)
	f.c.key = filepath.Join(temp(t), "keys/age.key")
	f.c.version = "test-1"
	must(t, keyGenerate(f.c))
	must(t, bindState(f.c))
	f.use(t)
	f.register(t, f.source(f.base, true))
	vaultFixture{c: f.c}.edit(t, "First", "")
	return f
}

func (f sourceSelectionFixture) records(t *testing.T) []deploymentRecord {
	t.Helper()
	records, err := deploymentRecordsRead(f.c)
	must(t, err)
	return records
}

func (f sourceSelectionFixture) detail(t *testing.T) SourceDetail {
	t.Helper()
	report, err := ReadSourceDetails()
	must(t, err)
	if len(report.Sources) != 1 {
		t.Fatalf("details = %+v", report)
	}
	return report.Sources[0]
}

func TestDeploymentRecordTracksActualInputs(t *testing.T) {
	f := newDeploymentFixture(t)
	if row := f.detail(t); row.Active != sourceUnknown || row.Pending != sourceUnknown {
		t.Fatalf("undeployed status = %+v", row)
	}
	must(t, reconcile(f.c, "plan"))
	if exists(deploymentRecordDir(f.c)) {
		t.Fatal("preview created a deployment record")
	}
	must(t, reconcile(f.c, "sync"))
	first := f.records(t)
	archive, err := currentArchiveFingerprint(f.c)
	must(t, err)
	if len(first) != 1 || first[0].Archive != archive || first[0].Version != "test-1" ||
		!reflect.DeepEqual(first[0].Sources["fixture"], f.source(f.base, true)) {
		t.Fatalf("records = %+v", first)
	}
	requirePrivateTree(t, deploymentRecordDir(f.c))
	if row := f.detail(t); row.Active != f.base || row.Pending != "false" {
		t.Fatalf("deployed status = %+v", row)
	}

	// CLI 버전만 바뀌면 세대도 기록도 그대로다.
	live := readActiveState(t, f.c)
	f.c.version = "test-2"
	must(t, reconcile(f.c, "sync"))
	if len(f.records(t)) != 1 || !readActiveState(t, f.c).equal(live) {
		t.Fatal("CLI version alone caused a deployment or record")
	}

	// pin 없이 선택 규칙만 바꿔도 실제로 사용한 규칙이 남는다.
	changed := f.source(f.base, true)
	changed.Phases = map[string]string{"alpha": "mid"}
	f.register(t, changed)
	if row := f.detail(t); row.Active != f.base || row.Pending != "true" {
		t.Fatalf("pending status = %+v", row)
	}
	must(t, reconcile(f.c, "sync"))
	records := f.records(t)
	if len(records) != 2 || !reflect.DeepEqual(records[1].Sources["fixture"], changed) ||
		records[1].Content != records[0].Content || records[1].Archive != archive {
		t.Fatalf("records = %+v", records)
	}
	history, err := ReadSourceHistory("fixture", false)
	must(t, err)
	if len(history.Deployments) != 2 || history.Deployments[0].Active || !history.Deployments[1].Active ||
		history.Deployments[1].Selection.URL != "" {
		t.Fatalf("history = %+v", history)
	}

	// 등록을 해제해도 아직 배포된 Source는 대기 상태로 보인다.
	put(t, filepath.Join(f.c.repo, legacySourceRegistryFile), "{}")
	if row := f.detail(t); row.Pinned || row.Active != f.base || row.Pending != "true" {
		t.Fatalf("unregistered status = %+v", row)
	}
}

func TestDeploymentRecordFailureIsRepairedWithoutRedeploy(t *testing.T) {
	f := newDeploymentFixture(t)
	dir := deploymentRecordDir(f.c)
	must(t, os.Mkdir(dir, 0755))
	must(t, os.Chmod(dir, 0755))
	err := reconcile(f.c, "sync")
	if err == nil || !strings.Contains(err.Error(), "runtime is active but its deployment record was not saved") {
		t.Fatalf("record failure = %v", err)
	}
	live := readActiveState(t, f.c)
	must(t, os.Remove(dir))
	if row := f.detail(t); row.Active != f.base || row.Pending != sourceUnknown {
		t.Fatalf("status without record = %+v", row)
	}
	must(t, reconcile(f.c, "sync"))
	if records := f.records(t); len(records) != 1 || records[0].Generation != filepath.Base(live.live) {
		t.Fatalf("records = %+v", records)
	}
	if !readActiveState(t, f.c).equal(live) {
		t.Fatal("repairing the record redeployed the runtime")
	}
}

// 지문을 읽은 뒤 Vault가 바뀌면 서로 다른 Vault의 지문과 내용을 함께 기록하지 않고 중단한다.
func TestDeploymentRejectsVaultChangedWhileReading(t *testing.T) {
	f := newDeploymentFixture(t)
	must(t, reconcile(f.c, "sync"))
	previous, err := os.ReadFile(f.c.archive)
	must(t, err)
	v := vaultFixture{c: f.c}
	v.save(t, "Second")
	before := f.records(t)
	replacement := filepath.Join(temp(t), "previous.enc")
	put(t, replacement, string(previous))
	sops, err := exec.LookPath("sops")
	must(t, err)
	bin := temp(t)
	put(t, filepath.Join(bin, "sops"), "#!/bin/sh\ncp '"+replacement+"' '"+f.c.archive+"'\nexec '"+sops+"' \"$@\"\n")
	must(t, os.Chmod(filepath.Join(bin, "sops"), 0700))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err = reconcile(f.c, "sync"); err == nil || !strings.Contains(err.Error(), "changed while it was being read") {
		t.Fatalf("mixed Vault was deployed: %v", err)
	}
	if !reflect.DeepEqual(f.records(t), before) {
		t.Fatal("failed read changed the deployment records")
	}
}

// 기록과 Provider 링크가 함께 실패하면 두 원인을 모두 알려야 한다.
func TestDeploymentReportsRecordAndLinkFailures(t *testing.T) {
	f := newDeploymentFixture(t)
	must(t, reconcile(f.c, "sync"))
	put(t, providerMarker(f.c, "claude"), "approved\n")
	live, err := livePath(f.c)
	must(t, err)
	plan, err := providerPreflight(f.c, live, providerPlanOptions{})
	must(t, err)
	link, err := providerLink(f.c, "claude")
	must(t, err)
	put(t, filepath.Join(link, "reviewer"), "unmanaged")
	put(t, filepath.Join(link, "skl-pre-alpha-fixture"), "unmanaged")
	archive, err := currentArchiveFingerprint(f.c)
	must(t, err)
	must(t, os.Chmod(deploymentRecordDir(f.c), 0755))
	err = applyDeployment(f.c, deployment{archiveBase: archive}, deploymentCandidate{live: live, links: plan}, nil)
	for _, want := range []string{"deployment record was not saved", "runtime committed"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("combined failure = %v, want %s", err, want)
		}
	}
}
