package core

import (
	"bytes"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type vaultFixture struct{ c config }

// 실제 sops와 age를 쓰되 홈, Vault, 키, 이력은 모두 합성 디렉터리에 둔다.
func newVaultFixture(t *testing.T) vaultFixture {
	t.Helper()
	integrationOnly(t)
	for _, name := range []string{"sops", "age-keygen"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip("missing " + name)
		}
	}
	c := fixtureConfig(t)
	home := temp(t)
	c.data = filepath.Join(home, ".local/share/tonys-agent-harness")
	c.archive = filepath.Join(temp(t), "capability.enc")
	c.key = filepath.Join(temp(t), "keys/age.key")
	must(t, keyGenerate(c))
	must(t, bindState(c))
	f := vaultFixture{c: c}
	f.use(t)
	t.Setenv("HOME", home)
	return f
}

func (f vaultFixture) use(t *testing.T) {
	t.Helper()
	t.Setenv("HARNESS_REPO", f.c.repo)
	t.Setenv("HARNESS_STATE", f.c.state)
	t.Setenv("HARNESS_VAULT", f.c.archive)
	t.Setenv("HARNESS_AGE_KEY", f.c.key)
}

const fixtureComposition = "\n\n```json composition\n{\"requires\":[%s],\"hints\":[]}\n```\n"

func (f vaultFixture) edit(t *testing.T, title, requires string) {
	t.Helper()
	if !exists(f.c.archive) && !exists(f.c.workspace) {
		must(t, emptyTree(f.c.workspace))
		must(t, writeWorkspaceBase(f.c, vaultAbsent))
	} else {
		must(t, reconcile(f.c, "unlock"))
	}
	put(t, filepath.Join(f.c.workspace, "agent/reviewer.md"),
		"# "+title+strings.Replace(fixtureComposition, "%s", requires, 1))
}

func (f vaultFixture) save(t *testing.T, title string) string {
	t.Helper()
	f.edit(t, title, "")
	must(t, reconcile(f.c, "sync"))
	return f.fingerprint(t)
}

func (f vaultFixture) fingerprint(t *testing.T) string {
	t.Helper()
	current, err := currentArchiveFingerprint(f.c)
	must(t, err)
	return current
}

func (f vaultFixture) history(t *testing.T) vaultHistory {
	t.Helper()
	h, err := vaultHistoryRead(f.c)
	must(t, err)
	return h
}

func (f vaultFixture) requireKinds(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	for _, r := range f.history(t).records {
		got = append(got, r.Kind+":"+r.Result)
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("history = %v, want %v", got, want)
	}
}

func (f vaultFixture) removeHistory(t *testing.T) {
	t.Helper()
	must(t, os.RemoveAll(f.history(t).dir))
}

/*
교체 직전이나 직후에 프로세스가 끝난 디스크 상태를 만든다.
기록은 예정 상태이고 편집본과 기준 지문은 저장 이전 그대로다.
*/
func (f vaultFixture) interrupt(t *testing.T, replaced bool) (previous, candidate string) {
	t.Helper()
	previous = f.save(t, "First")
	old, err := readRegular(f.c.archive)
	must(t, err)
	candidate = f.save(t, "Second")
	h := f.history(t)
	must(t, reconcile(f.c, "unlock"))
	must(t, h.close(vaultPending))
	must(t, writeWorkspaceCandidate(f.c, previous, candidate))
	if !replaced {
		must(t, atomicWrite(f.c.archive, old))
	}
	return previous, candidate
}

func TestVaultHistoryKeepsBothSidesOfSave(t *testing.T) {
	f := newVaultFixture(t)
	first := f.save(t, "First")
	f.requireKinds(t, "SAVE:COMMITTED")
	f.removeHistory(t)
	second := f.save(t, "Second")
	f.requireKinds(t, "IMPORTED:COMMITTED", "SAVE:COMMITTED")
	h := f.history(t)
	for _, fingerprint := range []string{first, second} {
		_, err := h.objectRead(fingerprint)
		must(t, err)
	}
	must(t, reconcile(f.c, "sync"))
	must(t, reconcile(f.c, "unlock"))
	must(t, reconcile(f.c, "sync"))
	f.requireKinds(t, "IMPORTED:COMMITTED", "SAVE:COMMITTED")
	if f.fingerprint(t) != second {
		t.Fatal("unchanged apply replaced the Vault")
	}
	err := filepath.Walk(h.dir, func(_ string, info os.FileInfo, err error) error {
		must(t, err)
		want := os.FileMode(0600)
		if info.IsDir() {
			want = 0700
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s mode = %o", info.Name(), info.Mode().Perm())
		}
		return nil
	})
	must(t, err)
}

func TestVaultHistoryFailureKeepsEveryInput(t *testing.T) {
	f := newVaultFixture(t)
	f.save(t, "First")
	active := readActiveState(t, f.c)
	h := f.history(t)
	for _, name := range []string{"objects", "records"} {
		f.edit(t, "Second", "")
		must(t, os.Chmod(filepath.Join(h.dir, name), 0500))
		if err := reconcile(f.c, "sync"); err == nil {
			t.Fatalf("save succeeded with unsafe %s", name)
		}
		must(t, os.Chmod(filepath.Join(h.dir, name), 0700))
		if !exists(f.c.workspace) || !readActiveState(t, f.c).equal(active) {
			t.Fatal("failed history write changed the Vault, workspace or Runtime")
		}
	}
	must(t, reconcile(f.c, "sync"))
}

func TestVaultInterruptedSaveCanBeApplied(t *testing.T) {
	for name, replaced := range map[string]bool{"before replacement": false, "after replacement": true} {
		t.Run(name, func(t *testing.T) {
			f := newVaultFixture(t)
			_, candidate := f.interrupt(t, replaced)
			before := f.history(t)
			unfinished, err := vaultUnfinished(f.c)
			must(t, err)
			if unfinished != vaultResumable {
				t.Fatal("interrupted save was not detected")
			}
			if err = reconcile(f.c, "plan"); err == nil || !strings.Contains(err.Error(), "run harness apply") {
				t.Fatalf("preview did not guide recovery: %v", err)
			}
			if after := f.history(t); after.records[1] != before.records[1] {
				t.Fatal("preview changed the history")
			}
			must(t, reconcile(f.c, "sync"))
			if exists(f.c.workspace) || exists(workspaceBasePath(f.c)) {
				t.Fatal("recovered save left the workspace open")
			}
			if replaced {
				f.requireKinds(t, "SAVE:COMMITTED", "SAVE:COMMITTED")
				if f.fingerprint(t) != candidate {
					t.Fatal("recovery encrypted the same content again")
				}
				return
			}
			f.requireKinds(t, "SAVE:COMMITTED", "SAVE:NOT_REPLACED", "SAVE:COMMITTED")
		})
	}
}

// 확정과 편집본 닫기 사이의 중단이다. 중단 뒤 편집한 내용도 이어서 저장할 수 있어야 한다.
func TestVaultRecoversBaseAfterFinalizedSave(t *testing.T) {
	f := newVaultFixture(t)
	f.interrupt(t, true)
	h := f.history(t)
	must(t, h.close(vaultCommitted))
	f.edit(t, "Third", "")
	must(t, reconcile(f.c, "sync"))
	f.requireKinds(t, "SAVE:COMMITTED", "SAVE:COMMITTED", "SAVE:COMMITTED")
}

// 다른 상태의 저장이나 이력 밖의 교체를 자신의 기준으로 채택하면 상대의 변경을 덮어쓴다.
func TestVaultRecoveryKeepsForeignChanges(t *testing.T) {
	f := newVaultFixture(t)
	f.save(t, "First")
	f.edit(t, "Mine", "")
	other := f
	other.c.state = filepath.Join(temp(t), "other")
	other.c.workspace = filepath.Join(other.c.state, "capability")
	other.c.runtime = filepath.Join(other.c.state, "runtime")
	must(t, privateDir(other.c.state))
	theirs := other.save(t, "Theirs")
	for _, command := range []string{"sync", "unlock", "lock"} {
		if reconcile(f.c, command) == nil {
			t.Fatalf("%s adopted another state's save", command)
		}
	}
	if f.fingerprint(t) != theirs || !exists(f.c.workspace) {
		t.Fatal("foreign Vault or local workspace was changed")
	}
}

func TestVaultHistoryPreservesExternalReplacement(t *testing.T) {
	f := newVaultFixture(t)
	f.save(t, "First")
	kept := f.history(t).dir + "-kept"
	must(t, os.Rename(f.history(t).dir, kept))
	external := f.save(t, "External")
	f.removeHistory(t)
	must(t, os.Rename(kept, f.history(t).dir))
	report, err := ReadVaultHistory()
	must(t, err)
	if report.CurrentRecorded || report.Unfinished || report.Versions[0].Current {
		t.Fatalf("external Vault reported as recorded: %+v", report)
	}
	f.save(t, "Third")
	f.requireKinds(t, "SAVE:COMMITTED", "EXTERNAL:COMMITTED", "SAVE:COMMITTED")
	if f.history(t).records[1].Candidate != external {
		t.Fatal("external Vault was not preserved")
	}
}

func TestVaultHistoryReadCreatesNothing(t *testing.T) {
	f := newVaultFixture(t)
	must(t, os.RemoveAll(f.c.state))
	report, err := ReadVaultHistory()
	must(t, err)
	if len(report.Versions) != 0 || exists(f.c.state) || exists(f.c.data) {
		t.Fatal("reading an empty history created state")
	}
}

func TestVaultHistoryRejectsUnsafeRoot(t *testing.T) {
	c := fixtureConfig(t)
	for name, data := range map[string]string{
		"empty": "", "checkout": filepath.Join(c.repo, "data"), "state": filepath.Join(c.state, "data"),
		"store": "/nix/store/data",
	} {
		c.data = data
		if _, err := vaultHistoryRead(c); err == nil {
			t.Errorf("%s history root accepted", name)
		}
	}
	root := temp(t)
	c.data = filepath.Join(root, "link")
	must(t, os.Symlink(temp(t), c.data))
	for _, path := range []string{c.data, filepath.Join(c.data, "not-created")} {
		c.data = path
		if _, err := vaultHistoryRead(c); err == nil || exists(filepath.Join(root, "link/not-created")) {
			t.Error("symlinked history root accepted")
		}
	}
	c.data = filepath.Join(root, "shared")
	must(t, os.Mkdir(c.data, 0700))
	must(t, os.Chmod(c.data, 0770))
	if _, err := vaultHistoryRead(c); err == nil {
		t.Error("group-writable history root accepted")
	}
}

func TestVaultHistoryRelocation(t *testing.T) {
	f := newVaultFixture(t)
	f.save(t, "First")
	old := f.c.archive
	f.c.archive = filepath.Join(temp(t), "moved.enc")
	f.use(t)
	data, err := os.ReadFile(old)
	must(t, err)
	put(t, f.c.archive, string(data))
	if RelocateVaultHistory(old) == nil {
		t.Fatal("history moved while the previous Vault exists")
	}
	must(t, os.Remove(old))
	put(t, f.c.archive, "unrelated")
	if RelocateVaultHistory(old) == nil {
		t.Fatal("history attached to unrelated content")
	}
	put(t, f.c.archive, string(data))
	report, err := ReadVaultHistory()
	must(t, err)
	if len(report.Versions) != 0 {
		t.Fatal("history was attached automatically")
	}
	must(t, RelocateVaultHistory(old))
	report, err = ReadVaultHistory()
	must(t, err)
	if len(report.Versions) != 1 || !report.Versions[0].Current {
		t.Fatalf("relocated history = %+v", report)
	}
	if err = RelocateVaultHistory(old); err == nil {
		t.Fatal("relocation repeated")
	}
}

// 첫 저장이 실패해 남은 빈 디렉터리는 이전을 막지 않지만 실제 이력은 합치거나 덮어쓰지 않는다.
func TestVaultRelocationKeepsTargetHistory(t *testing.T) {
	f := newVaultFixture(t)
	f.save(t, "First")
	old, from := f.c.archive, f.history(t).dir
	f.c.archive = filepath.Join(temp(t), "moved.enc")
	f.use(t)
	must(t, os.Rename(old, f.c.archive))
	h := f.history(t)
	must(t, h.prepare(f.c))
	must(t, h.objectSave(f.c, []byte("kept")))
	if err := RelocateVaultHistory(old); err == nil || !strings.Contains(err.Error(), "already has its own history") {
		t.Fatalf("target history was replaced: %v", err)
	}
	kept, err := h.objectRead(hashBytes([]byte("kept")))
	must(t, err)
	if string(kept) != "kept" || !exists(from) {
		t.Fatal("refused relocation changed a history")
	}
	must(t, os.Remove(h.object(hashBytes([]byte("kept")))))
	must(t, h.prepare(f.c))
	must(t, RelocateVaultHistory(old))
	f.requireKinds(t, "SAVE:COMMITTED")
}

// 권한 검사를 통과한 뒤의 쓰기 실패다. 파일 크기 제한은 용량 부족처럼 쓰는 도중에 실패한다.
// 제한이 테스트 도구의 로그 쓰기까지 막지 않도록 별도 프로세스에서 실행한다.
func TestVaultHistoryWriteFailureKeepsVault(t *testing.T) {
	if os.Getenv("HARNESS_TEST_WRITE_FAILURE") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestVaultHistoryWriteFailureKeepsVault$", "-test.v")
		cmd.Env = append(os.Environ(), "HARNESS_TEST_WRITE_FAILURE=1")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "--- PASS: TestVaultHistoryWriteFailureKeepsVault") {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	c := fixtureConfig(t)
	c.data = filepath.Join(temp(t), "data")
	c.archive = filepath.Join(temp(t), "capability.enc")
	put(t, c.archive, "current")
	baseline, err := currentArchiveFingerprint(c)
	must(t, err)
	h, err := vaultHistoryRead(c)
	must(t, err)
	must(t, h.preserve(c, true))
	change := vaultReplacement{kind: vaultKindSave, baseline: baseline, currentReadable: true,
		cipher: bytes.Repeat([]byte("c"), 4096)}
	fail := func(name string, size uint64) {
		t.Helper()
		var limit syscall.Rlimit
		must(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit))
		signal.Ignore(syscall.SIGXFSZ)
		defer signal.Reset(syscall.SIGXFSZ)
		small := limit
		small.Cur = size
		must(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &small))
		err := vaultReplace(c, change)
		must(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit))
		if err == nil || !strings.Contains(err.Error(), "history could not be written") {
			t.Fatalf("%s: %v", name, err)
		}
		must(t, verifyArchiveFingerprint(c, baseline))
	}
	must(t, privateDir(c.workspace))
	must(t, writeWorkspaceBase(c, baseline))
	// 보관본은 제한보다 크고 기록은 작다. 보관본 실패를 무시하면 교체까지 진행된다.
	fail("object", 1024)
	must(t, h.objectSave(c, change.cipher))
	// 후보 지문은 들어가지만 기록은 들어가지 않는 크기다.
	fail("record", 200)
	opened, candidate, err := workspaceBaseRead(c)
	must(t, err)
	if opened != baseline || candidate != hashBytes(change.cipher) {
		t.Fatal("candidate was not stored before the replacement record")
	}
	must(t, vaultReplace(c, change))
	must(t, verifyArchiveFingerprint(c, hashBytes(change.cipher)))
}

// 보관본이 손상되거나 사라졌으면 교체 직전의 파일이 마지막 정상 사본이다.
func TestVaultSaveRepairsStoredCurrentVersion(t *testing.T) {
	f := newVaultFixture(t)
	for _, title := range []string{"Damaged", "Missing"} {
		current := f.save(t, title)
		path := f.history(t).object(current)
		must(t, os.Remove(path))
		if title == "Damaged" {
			put(t, path, "damaged")
		}
		f.save(t, title+" next")
		_, err := f.history(t).objectRead(current)
		must(t, err)
	}
}

// 이전 저장과 지문이 같더라도 새로 연 편집본은 그 저장의 결과가 아니다.
func TestVaultReopenedWorkspaceKeepsExternalReplacement(t *testing.T) {
	f := newVaultFixture(t)
	f.save(t, "First")
	first, err := readRegular(f.c.archive)
	must(t, err)
	saved := f.save(t, "Second")
	second, err := readRegular(f.c.archive)
	must(t, err)
	put(t, f.c.archive, string(first))
	f.edit(t, "Mine", "")
	put(t, f.c.archive, string(second))
	if err = reconcile(f.c, "sync"); err == nil || !strings.Contains(err.Error(), "vault changed since") {
		t.Fatalf("external replacement was adopted: %v", err)
	}
	if f.fingerprint(t) != saved || !exists(f.c.workspace) {
		t.Fatal("external Vault or workspace was changed")
	}
}

func TestVaultDamagedRecordExplainsExit(t *testing.T) {
	f := newVaultFixture(t)
	f.save(t, "First")
	h := f.history(t)
	put(t, filepath.Join(h.dir, "records/v000001.json"), "")
	for _, command := range []string{"plan", "sync", "unlock"} {
		if err := reconcile(f.c, command); err == nil || !strings.Contains(err.Error(), "move "+h.dir) {
			t.Fatalf("%s: %v", command, err)
		}
	}
	must(t, os.Rename(h.dir, filepath.Join(temp(t), "kept")))
	f.save(t, "Second")
	f.requireKinds(t, "IMPORTED:COMMITTED", "SAVE:COMMITTED")
}
