package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestVaultRestoreReplacesOnlyVault(t *testing.T) {
	f := newVaultFixture(t)
	first := f.save(t, "First")
	second := f.save(t, "Second")
	runtime := readActiveState(t, f.c)
	registry, err := sourceRegistryRead(f.c.repo)
	must(t, err)

	report, err := RestoreVault("v000001", true)
	must(t, err)
	if report.Result != "PLANNED" || report.DeploymentReady != readyTrue ||
		!slices.Equal(report.Changes, []string{"modified agent/reviewer.md"}) {
		t.Fatalf("preview = %+v", report)
	}
	f.requireKinds(t, "SAVE:COMMITTED", "SAVE:COMMITTED")
	if f.fingerprint(t) != second {
		t.Fatal("preview changed the Vault")
	}

	report, err = RestoreVault("v000001", false)
	must(t, err)
	if report.Result != "RESTORED" || !report.VaultChanged || report.RuntimeChanged || report.SourcePinsChanged {
		t.Fatalf("report = %+v", report)
	}
	after := readActiveState(t, f.c)
	after.archive = runtime.archive
	now, err := sourceRegistryRead(f.c.repo)
	must(t, err)
	if f.fingerprint(t) != first || !after.equal(runtime) || string(now.data) != string(registry.data) {
		t.Fatal("restore changed more than the Vault")
	}
	f.requireKinds(t, "SAVE:COMMITTED", "SAVE:COMMITTED", "RESTORE:COMMITTED")

	// 같은 암호문이면 원래 ID와 복원 ID 모두 현재 내용이다.
	for _, id := range []string{"v000001", "v000003"} {
		report, err = RestoreVault(id, false)
		must(t, err)
		if report.Result != "UP_TO_DATE" || report.VaultChanged {
			t.Fatalf("repeated restore = %+v", report)
		}
	}
	f.requireKinds(t, "SAVE:COMMITTED", "SAVE:COMMITTED", "RESTORE:COMMITTED")
	must(t, reconcile(f.c, "sync"))
}

func TestVaultRestoreRecoversMissingAndDamagedFile(t *testing.T) {
	f := newVaultFixture(t)
	first := f.save(t, "First")
	must(t, os.Remove(f.c.archive))
	_, err := RestoreVault("v000001", false)
	must(t, err)
	put(t, f.c.archive, "damaged")
	_, err = RestoreVault("v000001", false)
	must(t, err)
	f.requireKinds(t, "SAVE:COMMITTED", "ABSENT:COMMITTED", "RESTORE:COMMITTED",
		"UNVERIFIED:COMMITTED", "RESTORE:COMMITTED")
	if f.fingerprint(t) != first {
		t.Fatal("Vault was not restored")
	}
	for _, id := range []string{"v000002", "v000004"} {
		if _, err = RestoreVault(id, false); err == nil {
			t.Fatalf("%s must not be restorable", id)
		}
	}
	target := filepath.Join(temp(t), "target")
	must(t, os.Rename(f.c.archive, target))
	must(t, os.Symlink(target, f.c.archive))
	if _, err = RestoreVault("v000001", false); err == nil || !exists(target) {
		t.Fatal("restore replaced an unsafe Vault path")
	}
}

func TestVaultRestoreRejectsUnusableInputs(t *testing.T) {
	f := newVaultFixture(t)
	f.save(t, "First")
	second := f.save(t, "Second")
	h := f.history(t)
	reject := func(name, reason string) {
		t.Helper()
		if _, err := RestoreVault("v000001", false); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("%s: %v", name, err)
		}
		if f.fingerprint(t) != second || len(f.history(t).records) != 2 {
			t.Errorf("%s changed the Vault or history", name)
		}
	}
	must(t, reconcile(f.c, "unlock"))
	reject("open workspace", "workspace is open")
	must(t, reconcile(f.c, "sync"))

	key, err := os.ReadFile(f.c.key)
	must(t, err)
	must(t, os.Remove(f.c.key))
	reject("missing key", "age identity")
	must(t, keyGenerate(f.c))
	reject("different key", "cannot decrypt")
	must(t, os.WriteFile(f.c.key, key, 0600))

	put(t, h.object(h.records[0].Candidate), "damaged object")
	reject("damaged version", "damaged")
}

// 구조가 안전한 과거 버전은 현재 계약에 맞지 않아도 복원하고 고칠 수 있어야 한다.
func TestVaultRestoreAllowsRepairableRelations(t *testing.T) {
	for name, content := range map[string]string{
		"missing": `"skl-mid-none-ljh"`, "cycle": `"reviewer"`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newVaultFixture(t)
			f.save(t, "Valid")
			f.edit(t, "Broken", content)
			f.storeWorkspace(t)
			report, err := RestoreVault("v000002", false)
			must(t, err)
			if report.Result != "RESTORED" || report.DeploymentReady != readyFalse || len(report.Warnings) == 0 {
				t.Fatalf("report = %+v", report)
			}
			must(t, reconcile(f.c, "unlock"))
			if reconcile(f.c, "sync") == nil {
				t.Fatal("invalid relation was deployed")
			}
			f.save(t, "Repaired")
		})
	}
}

// 과거 CLI가 저장한 버전처럼 현재 검증을 거치지 않은 암호문을 이력에만 추가한다.
func (f vaultFixture) storeWorkspace(t *testing.T) {
	t.Helper()
	plain, err := pack(f.c.workspace)
	must(t, err)
	cipher, err := sopsRun(f.c, plain, true)
	must(t, err)
	h := f.history(t)
	live, _ := h.committed()
	must(t, h.objectSave(f.c, cipher))
	_, err = h.add(f.c, vaultRecord{Kind: vaultKindSave, Result: vaultNotReplaced, Previous: live.Candidate,
		Candidate: hashBytes(cipher)})
	must(t, err)
	must(t, workspaceClose(f.c))
}

func TestVaultRestoreDoesNotFetchSources(t *testing.T) {
	f := newVaultFixture(t)
	f.save(t, "Valid")
	f.edit(t, "External", `"skl-pre-alpha-fixture"`)
	f.storeWorkspace(t)
	registry, err := json.Marshal(map[string]source{"fixture": {
		URL: "https://github.com/example/fixture", Revision: strings.Repeat("a", 40), Path: "skills", ID: "skills",
		Collection: true, Phases: map[string]string{"alpha": "pre"},
	}})
	must(t, err)
	put(t, filepath.Join(f.c.repo, "source/registry-sources.json"), string(registry))
	bin := temp(t)
	marker := filepath.Join(bin, "called")
	put(t, filepath.Join(bin, "git"), "#!/bin/sh\ntouch '"+marker+"'\nexit 1\n")
	must(t, os.Chmod(filepath.Join(bin, "git"), 0700))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	report, err := RestoreVault("v000002", false)
	must(t, err)
	if report.Result != "RESTORED" || report.DeploymentReady != readyUnknown || exists(marker) {
		t.Fatalf("report = %+v, network = %t", report, exists(marker))
	}
}

func TestStatusGuidesVaultHistory(t *testing.T) {
	f := newVaultFixture(t)
	f.interrupt(t, true)
	status, err := ReadStatus()
	must(t, err)
	if status.Next != "harness apply" {
		t.Fatalf("interrupted save next = %q", status.Next)
	}
	must(t, reconcile(f.c, "sync"))
	must(t, os.Remove(f.c.archive))
	status, err = ReadStatus()
	must(t, err)
	if status.Next != "harness vault history" {
		t.Fatalf("missing Vault next = %q", status.Next)
	}
}

func TestVaultInterruptedSaveStopsOnUnknownFile(t *testing.T) {
	f := newVaultFixture(t)
	previous, _ := f.interrupt(t, true)
	put(t, f.c.archive, "unknown bytes")
	for _, command := range []string{"plan", "sync"} {
		if err := reconcile(f.c, command); err == nil || !strings.Contains(err.Error(), "harness vault restore ID") {
			t.Fatalf("%s accepted an unknown Vault: %v", command, err)
		}
	}
	history, err := ReadVaultHistory()
	must(t, err)
	status, err := ReadStatus()
	must(t, err)
	if history.Next != "harness vault restore ID" || status.Next != "harness vault history" {
		t.Fatalf("next = %q, %q", history.Next, status.Next)
	}
	if _, err := RestoreVault("v000001", false); err == nil || !strings.Contains(err.Error(), "workspace is open") {
		t.Fatalf("restore ignored the open workspace: %v", err)
	}
	must(t, os.Rename(f.c.workspace, filepath.Join(temp(t), "kept")))
	report, err := RestoreVault("v000001", false)
	must(t, err)
	if report.Result != "RESTORED" || report.Comparable || f.fingerprint(t) != previous {
		t.Fatalf("report = %+v", report)
	}
	f.requireKinds(t, "SAVE:COMMITTED", "SAVE:ABANDONED", "UNVERIFIED:COMMITTED", "RESTORE:COMMITTED")
	kept, err := f.history(t).objectRead(hashBytes([]byte("unknown bytes")))
	must(t, err)
	if !bytes.Equal(kept, []byte("unknown bytes")) {
		t.Fatal("unknown bytes were lost")
	}
}

func TestVaultRestoreWithoutHistoryCreatesNothing(t *testing.T) {
	f := newVaultFixture(t)
	must(t, os.RemoveAll(f.c.state))
	if _, err := RestoreVault("v000001", true); err == nil || exists(f.c.state) || exists(f.c.data) {
		t.Fatal("restore without history created state")
	}
}
