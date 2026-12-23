package core

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanDoesNotCommit(t *testing.T) {
	c := fixtureConfig(t)
	fixtureTree(t, c.workspace)
	must(t, writeWorkspaceBase(c, "absent"))
	before, err := pack(c.workspace)
	must(t, err)
	must(t, reconcile(c, "plan"))
	if exists(c.archive) || exists(filepath.Join(c.runtime, "skills")) {
		t.Fatal("plan committed state")
	}
	after, err := pack(c.workspace)
	must(t, err)
	if !bytes.Equal(before, after) {
		t.Fatal("plan changed workspace")
	}
	if exists(c.runtime) {
		t.Fatal("plan created runtime directory")
	}
}

func TestReconcileRejectsArchiveChangedSinceWorkspaceOpened(t *testing.T) {
	c := fixtureConfig(t)
	fixtureTree(t, c.workspace)
	put(t, c.archive, "archive opened with")
	baseline, err := currentArchiveFingerprint(c)
	must(t, err)
	must(t, writeWorkspaceBase(c, baseline))
	put(t, c.archive, "archive pulled from another checkout")
	before, err := pack(c.workspace)
	must(t, err)

	err = reconcile(c, "sync")
	if err == nil || !strings.Contains(err.Error(), "vault changed since workspace opened") {
		t.Fatalf("sync error = %v, want stale workspace rejection", err)
	}
	got, err := pack(c.workspace)
	must(t, err)
	if !bytes.Equal(before, got) {
		t.Fatal("stale workspace was changed")
	}
	archive, err := os.ReadFile(c.archive)
	must(t, err)
	if string(archive) != "archive pulled from another checkout" {
		t.Fatal("pulled archive was overwritten")
	}
	if exists(c.runtime) {
		t.Fatal("stale workspace changed runtime")
	}
}

func TestWorkspaceWithoutBaselineCanAdoptMissingArchive(t *testing.T) {
	// 기준값과 Vault가 모두 없는 작업 공간을 준비한다.
	c := fixtureConfig(t)
	fixtureTree(t, c.workspace)

	// 작업 공간의 기준값을 확인한다.
	baseline, err := checkWorkspaceBase(c)

	// Vault가 없다는 상태를 기준값으로 기록한다.
	must(t, err)
	data, err := os.ReadFile(workspaceBasePath(c))
	must(t, err)
	if baseline != "absent" || string(data) != "absent\n" {
		t.Fatalf("workspace baseline = %q, file = %q, want absent", baseline, data)
	}
}

func TestWorkspaceWithoutBaselineCannotAdoptExistingVault(t *testing.T) {
	// 기존 Vault가 있고 기준값은 없는 작업 공간을 준비한다.
	c := fixtureConfig(t)
	fixtureTree(t, c.workspace)
	put(t, c.archive, "existing archive")

	// 작업 공간의 기준값을 확인한다.
	_, err := checkWorkspaceBase(c)

	// 검사가 실패하며 작업 공간에 기준값을 기록하지 않는다.
	if err == nil || !strings.Contains(err.Error(), "workspace baseline missing") {
		t.Fatalf("unexpected result: %v", err)
	}
	if exists(workspaceBasePath(c)) {
		t.Fatal("existing vault was adopted as the workspace baseline")
	}
}

func TestEditWithoutApplyRetainsWorkspace(t *testing.T) {
	c := fixtureConfig(t)
	fixtureTree(t, c.workspace)
	must(t, writeWorkspaceBase(c, "absent"))
	t.Setenv("VISUAL", "true")
	must(t, editTarget(c, "agent/reviewer", false))
	if !exists(c.workspace) || exists(c.archive) || exists(c.runtime) {
		t.Fatal("edit changed a deployment boundary")
	}
}

func TestSetupExplicitSource(t *testing.T) {
	c := fixtureConfig(t)
	source := filepath.Join(filepath.Dir(c.repo), "manual-source")
	fixtureTree(t, source)
	must(t, initialize(c, []string{"copy", source}))
	before, err := pack(source)
	must(t, err)
	after, err := pack(c.workspace)
	must(t, err)
	if !bytes.Equal(before, after) {
		t.Fatal("explicit initialization lost data")
	}
}

func TestSetupRejectsExistingStateInsteadOfApplying(t *testing.T) {
	c := fixtureConfig(t)
	fixtureTree(t, c.workspace)

	err := setup(c, []string{"empty"})
	if err == nil || !strings.Contains(err.Error(), "already initialized") {
		t.Fatalf("existing state did not require apply: %v", err)
	}
	if !exists(c.workspace) || exists(c.archive) || exists(filepath.Join(c.runtime, "skills")) {
		t.Fatal("rejected init changed managed state")
	}
}

func TestReconcileRepairsRuntimeAndPreservesUnsafeState(t *testing.T) {
	integrationOnly(t)
	for _, tool := range []string{"age-keygen", "sops"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("missing " + tool)
		}
	}

	c := fixtureConfig(t)
	must(t, os.Remove(c.key))
	c.key = filepath.Join(c.state, "test-keys", "age.key")
	must(t, keyGenerate(c))
	fixtureTree(t, c.workspace)
	must(t, writeWorkspaceBase(c, "absent"))
	must(t, reconcile(c, "sync"))
	previous, err := livePath(c)
	must(t, err)
	if previous == "" {
		t.Fatal("initial reconcile did not activate runtime")
	}
	archiveBefore, err := readRegular(c.archive)
	must(t, err)
	put(t, filepath.Join(c.runtime, ".next"), "unmanaged activation state")
	err = reconcile(c, "sync")
	if err == nil || !strings.Contains(err.Error(), "unmanaged runtime activation link") {
		t.Fatalf("unmanaged activation state was accepted: %v", err)
	}
	stillLive, err := livePath(c)
	must(t, err)
	archiveAfterFailure, err := readRegular(c.archive)
	must(t, err)
	if stillLive != previous || !bytes.Equal(archiveBefore, archiveAfterFailure) ||
		!exists(filepath.Join(c.runtime, ".next")) {
		t.Fatal("rejected activation state changed managed data")
	}
	must(t, os.Remove(filepath.Join(c.runtime, ".next")))

	link := filepath.Join(c.runtime, "skills")
	must(t, os.Remove(link))
	dangling := filepath.Join(c.runtime, "generation-missing")
	must(t, os.Symlink(dangling, link))
	must(t, reconcile(c, "plan"))
	if live, err := livePath(c); err != nil || live != "" {
		t.Fatalf("plan changed dangling runtime: live=%q err=%v", live, err)
	}
	archiveAfterPlan, err := readRegular(c.archive)
	must(t, err)
	if !bytes.Equal(archiveBefore, archiveAfterPlan) {
		t.Fatal("plan changed the vault while runtime was dangling")
	}

	must(t, reconcile(c, "sync"))
	repaired, err := livePath(c)
	must(t, err)
	if repaired == "" || repaired == previous || !exists(repaired) {
		t.Fatalf("reconcile did not repair runtime: previous=%q repaired=%q", previous, repaired)
	}
	archiveAfterApply, err := readRegular(c.archive)
	must(t, err)
	if !bytes.Equal(archiveBefore, archiveAfterApply) {
		t.Fatal("runtime repair changed the vault")
	}
}

func TestDeploymentReportNamesOutcome(t *testing.T) {
	for _, tc := range []struct {
		name  string
		d     deployment
		drift bool
		want  string
	}{
		{name: "up to date", want: "UP_TO_DATE "},
		{name: "applied", d: deployment{changed: true}, want: "APPLIED "},
		{name: "planned", d: deployment{plan: true}, drift: true, want: "PLANNED "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			must(t, deploymentReportTo(tc.d, tc.drift, changeSet{}, &output))
			if !strings.HasPrefix(output.String(), tc.want) {
				t.Fatalf("got %q want prefix %q", output.String(), tc.want)
			}
		})
	}
}

func TestDeploymentCandidateRunsOneFullValidation(t *testing.T) {
	// 검증기 호출마다 기록을 남기는 후보를 준비한다.
	c := fixtureConfig(t)
	fixtureTree(t, c.workspace)
	put(t, filepath.Join(c.workspace, "skill/fixture/SKILL.md"),
		"# Fixture\n\n```json composition\n{\"requires\":[],\"hints\":[]}\n```\n")
	c.validatorDir = filepath.Join(c.repo, "core")
	put(t, filepath.Join(c.validatorDir, "skill-validate.sh"),
		"#!/bin/sh\nprintf x >> \"$HARNESS_VALIDATOR_LOG\"\n")
	log := filepath.Join(c.state, "validator.log")
	t.Setenv("HARNESS_VALIDATOR_LOG", log)

	// 구조 검사와 배포 검증을 순서대로 실행한다.
	must(t, validateStructure(c.workspace))
	_, _, err := deploymentNodes(c, c.workspace)

	// 전체 검증은 정확히 한 번 실행된다.
	must(t, err)
	data, err := os.ReadFile(log)
	must(t, err)
	if string(data) != "x" {
		t.Fatalf("full validator calls = %d, want 1", len(data))
	}
}

func TestValidateStructureRejectsUnsafeLocalInput(t *testing.T) {
	for _, name := range []string{".env.production", "unexpected.txt"} {
		t.Run(name, func(t *testing.T) {
			c := fixtureConfig(t)
			fixtureTree(t, c.workspace)
			put(t, filepath.Join(c.workspace, name), "fixture")
			if err := validateStructure(c.workspace); err == nil {
				t.Fatalf("unsafe local input %s accepted", name)
			}
		})
	}
}

// 실제 SOPS/age 설치 환경에서 초기화 완료 후 재초기화가 상태를 보존하는지 검증한다.
func TestSetupIntegration(t *testing.T) {
	integrationOnly(t)
	for _, name := range []string{"sops", "age-keygen"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip("missing " + name)
		}
	}
	c := fixtureConfig(t)
	must(t, os.Remove(c.key))
	// 키 디렉터리는 사용자 전용이어야 한다.
	c.key = filepath.Join(c.state, "test-keys", "age.key")
	source := filepath.Join(filepath.Dir(c.repo), "main-v13", "capability")
	must(t, os.MkdirAll(filepath.Dir(source), 0700))
	fixtureTree(t, source)
	must(t, setup(c, []string{source}))
	if exists(c.workspace) || !exists(source) {
		t.Fatal("setup left workspace or removed original")
	}
	before, err := readRegular(c.archive)
	must(t, err)
	live, err := livePath(c)
	must(t, err)
	err = setup(c, []string{source})
	if err == nil || !strings.Contains(err.Error(), "already initialized") {
		t.Fatalf("repeated init was not rejected: %v", err)
	}
	after, err := readRegular(c.archive)
	must(t, err)
	again, err := livePath(c)
	must(t, err)
	if !bytes.Equal(before, after) || live != again {
		t.Fatal("repeated setup changed state")
	}
}

func TestSetupEmptyIntegration(t *testing.T) {
	integrationOnly(t)
	if _, err := exec.LookPath("age-keygen"); err != nil {
		t.Skip("missing age-keygen")
	}
	c := fixtureConfig(t)
	must(t, os.Remove(c.key))
	c.key = filepath.Join(c.state, "test-keys", "age.key")
	must(t, setup(c, []string{"empty"}))

	if !exists(c.workspace) {
		t.Fatal("empty setup did not prepare workspace")
	}
	if exists(c.archive) || exists(filepath.Join(c.runtime, "skills")) {
		t.Fatal("empty setup activated persistent state")
	}
}

func TestLockCommitRechecksWorkspaceBase(t *testing.T) {
	// Vault가 바뀌기 전에 열어 둔 작업 공간을 준비한다.
	c := fixtureConfig(t)
	fixtureTree(t, c.workspace)
	must(t, writeWorkspaceBase(c, "absent"))
	snapshot, err := pack(c.workspace)
	must(t, err)
	put(t, c.archive, "new archive")

	// 기준이 지난 작업 공간을 저장한다.
	_, err = lockCommit(c, c.state, snapshot, snapshot)

	// 기준값 검사가 저장을 거부하고 작업 공간을 보존한다.
	if err == nil || !strings.Contains(err.Error(), "vault changed since workspace opened") {
		t.Fatalf("unexpected commit result: %v", err)
	}
	if !exists(c.workspace) {
		t.Fatal("concurrent change lost the workspace")
	}
}

func TestTwoWorkspacesShareVaultLockIntegration(t *testing.T) {
	integrationOnly(t)
	for _, tool := range []string{"age-keygen", "sops"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("missing " + tool)
		}
	}
	sharedVault := func(t *testing.T) (config, config, []byte) {
		t.Helper()
		first, second := fixtureConfig(t), fixtureConfig(t)
		first.key = filepath.Join(filepath.Dir(first.key), "keys", "identity")
		must(t, keyGenerate(first))
		second.archive, second.key = first.archive, first.key
		fixtureTree(t, first.workspace)
		fixtureTree(t, second.workspace)
		must(t, writeWorkspaceBase(first, "absent"))
		must(t, writeWorkspaceBase(second, "absent"))
		snapshot, err := pack(second.workspace)
		must(t, err)
		return first, second, snapshot
	}

	t.Run("another workspace owns the lock", func(t *testing.T) {
		// 첫 작업 공간이 공유 Vault의 잠금을 획득한 상태를 준비한다.
		first, second, snapshot := sharedVault(t)
		lock, err := vaultOperationLock(first)
		must(t, err)
		t.Cleanup(func() { must(t, lock.Close()) })

		// 두 번째 작업 공간에서 저장을 시도한다.
		_, err = lockCommit(second, second.state, snapshot, snapshot)

		// 잠금이 두 번째 저장을 차단한다.
		if err == nil || !strings.Contains(err.Error(), "operation busy") {
			t.Fatalf("concurrent writer was not blocked: %v", err)
		}
		if exists(first.archive) || !exists(second.workspace) {
			t.Fatal("blocked writer changed vault or removed workspace")
		}
	})

	t.Run("another workspace already committed", func(t *testing.T) {
		// 두 번째 작업 공간을 연 뒤 첫 작업 공간의 저장을 완료한다.
		first, second, snapshot := sharedVault(t)
		must(t, reconcile(first, "sync"))
		written, err := readRegular(first.archive)
		must(t, err)

		// 두 번째 작업 공간에서 기준이 지난 스냅샷의 저장을 시도한다.
		_, err = lockCommit(second, second.state, snapshot, snapshot)

		// 기준이 지난 저장은 거부되며 작업 공간과 암호문을 모두 보존한다.
		if err == nil || !strings.Contains(err.Error(), "vault changed") {
			t.Fatalf("stale second workspace was not rejected: %v", err)
		}
		workspace, err := pack(second.workspace)
		must(t, err)
		cipher, err := readRegular(first.archive)
		must(t, err)
		if !bytes.Equal(snapshot, workspace) || !bytes.Equal(written, cipher) {
			t.Fatal("rejected writer changed workspace or ciphertext")
		}
	})
}

func TestStageCleanupStaysInsideLockedState(t *testing.T) {
	base := temp(t)
	for _, name := range []string{"state[1]", "state["} {
		t.Run(name, func(t *testing.T) {
			c := config{state: filepath.Join(base, name)}
			neighbor := filepath.Join(base, "state1/stage-123/file")
			put(t, neighbor, "keep")
			removed := []string{"stage-123", "stage-reviewed-source-456"}
			for _, entry := range removed {
				put(t, filepath.Join(c.state, entry, "plain"), "temporary")
			}
			kept := []string{"stage-fixture/file", "stage-12a/file", "stage-789", "mystage-1/file"}
			for _, entry := range kept {
				put(t, filepath.Join(c.state, entry), "keep")
			}
			must(t, os.Symlink(filepath.Dir(neighbor), filepath.Join(c.state, "stage-999")))

			must(t, stageCleanup(c))

			for _, entry := range removed {
				if exists(filepath.Join(c.state, entry)) {
					t.Errorf("temporary plaintext remained: %s", entry)
				}
			}
			for _, entry := range append(kept, "stage-999") {
				if !exists(filepath.Join(c.state, entry)) {
					t.Errorf("unrelated entry removed: %s", entry)
				}
			}
			if !exists(neighbor) {
				t.Error("another state directory was changed")
			}
		})
	}
}
