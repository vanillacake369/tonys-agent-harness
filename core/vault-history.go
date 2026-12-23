package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const (
	vaultAbsent = "absent"

	vaultKindSave       = "SAVE"
	vaultKindRestore    = "RESTORE"
	vaultKindImported   = "IMPORTED"
	vaultKindExternal   = "EXTERNAL"
	vaultKindUnverified = "UNVERIFIED"
	vaultKindAbsent     = "ABSENT"

	vaultPending     = "PENDING"
	vaultCommitted   = "COMMITTED"
	vaultNotReplaced = "NOT_REPLACED"
	vaultAbandoned   = "ABANDONED"
)

var vaultRecordIDPattern = regexp.MustCompile(`^v[0-9]{6}$`)

// 교체는 끝났지만 이력을 확정하지 못한 상태다. 다음 쓰기 명령이 지문으로 판정해 마무리한다.
var errVaultHistoryIncomplete = errors.New("vault replaced; history is not finalized; run harness apply")

var errVaultUndecided = errors.New("vault differs from both sides of an interrupted save; " +
	"run harness vault history, then harness vault restore ID")

/*
암호문 교체 한 번을 나타낸다. Candidate는 보관한 암호문의 SHA-256이자 내용 ID다.
같은 암호문을 복원해도 ID가 다르므로 두 시점을 구분할 수 있다.
State는 쓰기를 수행한 상태만 식별하며 경로나 스킬 ID는 기록하지 않는다.
*/
type vaultRecord struct {
	SchemaVersion int    `json:"schema_version"`
	ID            string `json:"id"`
	Time          string `json:"time"`
	Parent        string `json:"parent,omitempty"`
	Kind          string `json:"kind"`
	Result        string `json:"result"`
	State         string `json:"state"`
	Previous      string `json:"previous,omitempty"`
	Candidate     string `json:"candidate"`
}

type vaultHistory struct {
	dir     string
	records []vaultRecord
}

func (r vaultRecord) valid() bool {
	fingerprint := func(s string) bool { return s == vaultAbsent || sourceCacheNamePattern.MatchString(s) }
	return r.SchemaVersion == 1 && vaultRecordIDPattern.MatchString(r.ID) && r.Kind != "" && r.Result != "" &&
		fingerprint(r.Candidate) && (r.Previous == "" || fingerprint(r.Previous))
}

func (h vaultHistory) last() (vaultRecord, bool) {
	if len(h.records) == 0 {
		return vaultRecord{}, false
	}
	return h.records[len(h.records)-1], true
}

// 확정된 마지막 교체가 현재 파일이어야 한다. 다르면 이력 밖에서 바뀐 것이다.
func (h vaultHistory) committed() (vaultRecord, bool) {
	for i := len(h.records) - 1; i >= 0; i-- {
		if h.records[i].Result == vaultCommitted {
			return h.records[i], true
		}
	}
	return vaultRecord{}, false
}

func (h vaultHistory) find(id string) (vaultRecord, error) {
	for _, record := range h.records {
		if record.ID == id {
			return record, nil
		}
	}
	return vaultRecord{}, fmt.Errorf("unknown Vault history ID: %q; run harness vault history", id)
}

func (h vaultHistory) object(fingerprint string) string {
	return filepath.Join(h.dir, "objects", fingerprint)
}
func (h vaultHistory) recordPath(id string) string {
	return filepath.Join(h.dir, "records", id+".json")
}

func vaultStateID(c config) string { return hashBytes([]byte(c.state))[:16] }

/*
이력은 체크아웃과 상태 디렉터리 밖에 두어 Git, Nix, 상태 정리의 대상이 되지 않게 한다.
루트를 정하지 않은 호출은 실제 사용자 디렉터리로 대체하지 않고 거부한다.
*/
func vaultHistoryDir(c config, archive string) (string, error) {
	if c.data == "" {
		return "", errors.New("history directory is not configured")
	}
	if inside(c.repo, c.data) || inside(c.state, c.data) || inside("/nix/store", c.data) {
		return "", errors.New("history directory must be outside the checkout, state directory and Nix store")
	}
	return filepath.Join(c.data, "vault-history", hashBytes([]byte(archive))[:16]), nil
}

/*
공용 데이터 디렉터리는 이미 있을 수 있으므로 소유자와 쓰기 권한만 검사한다.
아직 없으면 만들어질 위치의 링크만 확인해, 저장할 때 거부될 구성을 편집과 미리보기에서 먼저 알린다.
*/
func vaultDataCheck(path string) error {
	unsafe := errors.New("unsafe history parent; verify ownership, symlinks and write permissions of " + path)
	existing := path
	for !exists(existing) {
		existing = filepath.Dir(existing)
	}
	real, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return err
	}
	if real != existing {
		return unsafe
	}
	if existing != path {
		return nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	isOwned := info.Sys().(*syscall.Stat_t).Uid == uint32(os.Getuid())
	if !info.IsDir() || !isOwned || info.Mode().Perm()&0022 != 0 {
		return unsafe
	}
	return nil
}

// 조회는 디렉터리를 만들지 않는다. 읽을 수 없는 기록을 건너뛰면 현재 버전을 잘못 판정하므로 중단한다.
func vaultHistoryRead(c config) (vaultHistory, error) { return vaultHistoryReadFor(c, c.archive) }

func vaultHistoryReadFor(c config, archive string) (vaultHistory, error) {
	dir, err := vaultHistoryDir(c, archive)
	if err != nil {
		return vaultHistory{}, err
	}
	history := vaultHistory{dir: dir}
	if err = vaultDataCheck(c.data); err != nil {
		return history, err
	}
	if !exists(dir) {
		return history, nil
	}
	if err = vaultHistoryCheck(dir); err != nil {
		return history, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, "records"))
	if os.IsNotExist(err) {
		return history, nil
	}
	if err != nil {
		return history, err
	}
	for _, entry := range entries {
		// 원자적 교체가 중단되면 이름이 다른 임시 파일이 남을 수 있다.
		id, isRecord := strings.CutSuffix(entry.Name(), ".json")
		if !isRecord {
			continue
		}
		record, err := vaultRecordRead(history.recordPath(id), id)
		if err != nil {
			return history, fmt.Errorf("%s; to continue, move %s elsewhere to keep it and retry; "+
				"a new history starts from the current Vault, "+
				"and a missing Vault can be recovered from its objects", PublicError(err), dir)
		}
		history.records = append(history.records, record)
	}
	return history, nil
}

func vaultHistoryDirs(dir string) []string {
	return []string{filepath.Dir(dir), dir, filepath.Join(dir, "objects"), filepath.Join(dir, "records")}
}

func vaultHistoryCheck(dir string) error {
	for _, path := range vaultHistoryDirs(dir) {
		if err := existingPrivateDir(path); err != nil {
			return fmt.Errorf("vault history: %w", err)
		}
	}
	return nil
}

func vaultRecordRead(path, id string) (vaultRecord, error) {
	var record vaultRecord
	data, err := readRegular(path)
	if err != nil {
		return record, err
	}
	if err = json.Unmarshal(data, &record); err != nil || !record.valid() || record.ID != id {
		return record, fmt.Errorf("invalid or unsupported Vault history record %s", id)
	}
	return record, nil
}

func (h vaultHistory) prepare(c config) error {
	if err := os.MkdirAll(c.data, 0700); err != nil {
		return err
	}
	if err := vaultDataCheck(c.data); err != nil {
		return err
	}
	for _, path := range vaultHistoryDirs(h.dir) {
		if err := privateDir(path); err != nil {
			return fmt.Errorf("vault history: %w", err)
		}
	}
	return nil
}

func (h vaultHistory) objectRead(fingerprint string) ([]byte, error) {
	data, err := readRegular(h.object(fingerprint))
	if err != nil {
		return nil, fmt.Errorf("stored Vault version cannot be read: %s", PublicError(err))
	}
	if hashBytes(data) != fingerprint {
		return nil, errors.New("stored Vault version is damaged")
	}
	return data, nil
}

// 손상된 보관본은 같은 내용으로 다시 쓴다. 정상 보관본은 바꾸지 않는다.
func (h vaultHistory) objectSave(c config, cipher []byte) error {
	if err := h.prepare(c); err != nil {
		return err
	}
	fingerprint := hashBytes(cipher)
	if _, err := h.objectRead(fingerprint); err == nil {
		return nil
	}
	return atomicWrite(h.object(fingerprint), cipher)
}

func (h *vaultHistory) add(c config, record vaultRecord) (vaultRecord, error) {
	if err := h.prepare(c); err != nil {
		return record, err
	}
	number := 0
	if last, ok := h.last(); ok {
		record.Parent = last.ID
		if _, err := fmt.Sscanf(last.ID, "v%06d", &number); err != nil {
			return record, err
		}
	}
	record.SchemaVersion, record.ID = 1, fmt.Sprintf("v%06d", number+1)
	record.State, record.Time = vaultStateID(c), time.Now().UTC().Format(time.RFC3339)
	if !record.valid() {
		return record, errors.New("invalid Vault history record")
	}
	h.records = append(h.records, record)
	return record, h.write(record)
}

func (h vaultHistory) write(record vaultRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return atomicWrite(h.recordPath(record.ID), append(data, '\n'))
}

func (h *vaultHistory) close(result string) error {
	last := &h.records[len(h.records)-1]
	last.Result = result
	return h.write(*last)
}

/*
이력에 없는 현재 파일을 교체하기 전에 원본 바이트를 보존한다.
기준 지문을 확인한 뒤 호출해야 다른 작업의 변경을 자신의 기준으로 채택하지 않는다.
*/
func (h *vaultHistory) preserve(c config, readable bool) error {
	current, err := currentArchiveFingerprint(c)
	if err != nil {
		return err
	}
	previous, known := h.committed()
	if known && previous.Candidate == current || !known && current == vaultAbsent {
		// 보관본이 손상되거나 사라졌다면 교체 직전의 파일이 마지막 정상 사본이다.
		return h.preserveBytes(c, current)
	}
	record := vaultRecord{Kind: vaultKindExternal, Result: vaultCommitted, Previous: previous.Candidate,
		Candidate: current}
	switch {
	case current == vaultAbsent:
		record.Kind = vaultKindAbsent
	case !readable:
		record.Kind = vaultKindUnverified
	case !known:
		record.Kind = vaultKindImported
	}
	if err = h.preserveBytes(c, current); err != nil {
		return err
	}
	_, err = h.add(c, record)
	return err
}

func (h vaultHistory) preserveBytes(c config, fingerprint string) error {
	if fingerprint == vaultAbsent {
		return nil
	}
	cipher, err := readRegular(c.archive)
	if err != nil {
		return err
	}
	if hashBytes(cipher) != fingerprint {
		return errors.New("vault changed while preserving its previous version")
	}
	return h.objectSave(c, cipher)
}

type vaultReplacement struct {
	kind, baseline string
	cipher         []byte
	// 현재 파일을 복호화하지 못한 복원에서만 false다.
	currentReadable bool
}

/*
Vault 잠금 안에서 이전 파일과 후보를 보관하고 교체 예정 기록을 남긴 뒤 원자적으로 교체한다.
교체 전 실패는 현재 파일을 유지한다. 교체 후 실패는 되돌리지 않고 교체된 것으로 보고한다.
*/
func vaultReplace(c config, change vaultReplacement) error {
	if err := verifyArchiveFingerprint(c, change.baseline); err != nil {
		return err
	}
	history, err := vaultHistoryRead(c)
	if err != nil {
		return err
	}
	if err = history.preserve(c, change.currentReadable); err != nil {
		return fmt.Errorf("vault unchanged; previous version could not be preserved: %s", PublicError(err))
	}
	err = history.objectSave(c, change.cipher)
	if err == nil && exists(c.workspace) {
		err = writeWorkspaceCandidate(c, change.baseline, hashBytes(change.cipher))
	}
	if err == nil {
		_, err = history.add(c, vaultRecord{Kind: change.kind, Result: vaultPending,
			Previous: change.baseline, Candidate: hashBytes(change.cipher)})
	}
	if err != nil {
		return fmt.Errorf("vault unchanged; history could not be written: %s", PublicError(err))
	}
	err = atomicWriteChecked(c.archive, change.cipher, func() error {
		return verifyArchiveFingerprint(c, change.baseline)
	})
	if err != nil && !errors.Is(err, errAtomicWriteDurability) {
		return errors.Join(err, history.close(vaultNotReplaced))
	}
	if closeErr := history.close(vaultCommitted); closeErr != nil {
		return errors.Join(err, errVaultHistoryIncomplete, closeErr)
	}
	return err
}

func vaultReplaced(err error) bool {
	return err == nil || errors.Is(err, errAtomicWriteDurability) || errors.Is(err, errVaultHistoryIncomplete)
}

/*
저장 직후 중단되면 편집본의 기준 지문만 이전 값으로 남는다.
현재 파일이 이 편집본에서 만든 후보일 때만 기준을 옮긴다. 그 밖의 교체는 다른 작업의 변경으로 본다.
*/
func workspaceBaseStale(c config, current string) (bool, error) {
	if !exists(c.workspace) {
		return false, nil
	}
	baseline, candidate, err := workspaceBaseRead(c)
	if os.IsNotExist(err) {
		return false, nil
	}
	return candidate == current && baseline != current, err
}

type vaultProgress int

const (
	vaultFinished vaultProgress = iota
	vaultResumable
	vaultUndecided
)

// 읽기 전용 조회와 미리보기에서 마무리할 저장이 있는지, apply로 마무리할 수 있는지 확인한다.
func vaultUnfinished(c config) (vaultProgress, error) {
	history, err := vaultHistoryRead(c)
	if err != nil {
		return vaultFinished, err
	}
	current, err := currentArchiveFingerprint(c)
	if err != nil {
		return vaultFinished, err
	}
	last, ok := history.last()
	if ok && last.Result == vaultPending {
		if current != last.Candidate && current != last.Previous {
			return vaultUndecided, nil
		}
		return vaultResumable, nil
	}
	stale, err := workspaceBaseStale(c, current)
	if err != nil || !stale {
		return vaultFinished, err
	}
	return vaultResumable, nil
}

/*
쓰기 명령은 작업 잠금 안에서 기준 지문을 검사하기 전에 중단된 저장을 마무리한다.
잠금 없이 먼저 확인하는 이유는 마무리할 것이 없는 편집까지 Vault 잠금으로 막지 않기 위해서다.
*/
func vaultRecover(c config) (resultErr error) {
	unfinished, err := vaultUnfinished(c)
	if err != nil || unfinished == vaultFinished {
		return err
	}
	lock, err := vaultOperationLock(c)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	return vaultSettle(c, false)
}

/*
Vault 잠금 안에서 현재 지문으로 중단된 교체의 결과를 판정한다.
이전도 후보도 아닌 파일은 자동으로 채택하지 않는다. 명시적 복원만 바이트를 보존하고 진행한다.
*/
func vaultSettle(c config, abandon bool) error {
	history, err := vaultHistoryRead(c)
	if err != nil {
		return err
	}
	current, err := currentArchiveFingerprint(c)
	if err != nil {
		return err
	}
	if last, ok := history.last(); ok && last.Result == vaultPending {
		if err = history.settlePending(c, current, abandon); err != nil {
			return err
		}
	}
	stale, err := workspaceBaseStale(c, current)
	if err != nil || !stale {
		return err
	}
	return writeWorkspaceBase(c, current)
}

func (h *vaultHistory) settlePending(c config, current string, abandon bool) error {
	last, _ := h.last()
	switch {
	case current == last.Candidate:
		return h.close(vaultCommitted)
	case current == last.Previous:
		return h.close(vaultNotReplaced)
	case !abandon:
		return errVaultUndecided
	}
	if err := h.preserveBytes(c, current); err != nil {
		return err
	}
	return h.close(vaultAbandoned)
}

type VaultVersion struct {
	ID      string `json:"id"`
	Time    string `json:"time"`
	Kind    string `json:"kind"`
	Result  string `json:"result"`
	Current bool   `json:"current"`
}

type VaultHistoryReport struct {
	SchemaVersion int            `json:"schema_version"`
	Versions      []VaultVersion `json:"versions"`
	// 0.0.7이나 수동 교체로 현재 파일이 이력에 없으면 false다.
	CurrentRecorded bool `json:"current_recorded"`
	Unfinished      bool `json:"unfinished"`
	// 중단된 저장을 마무리할 명령이다. 없으면 빈 문자열이다.
	Next string `json:"next_action"`
}

// 복호화, 잠금, 상태 생성 없이 기록만 읽는다.
func ReadVaultHistory() (VaultHistoryReport, error) {
	report := VaultHistoryReport{SchemaVersion: 1, Versions: []VaultVersion{}}
	c, err := loadConfig()
	if err != nil {
		return report, err
	}
	history, err := vaultHistoryRead(c)
	if err != nil {
		return report, err
	}
	current, err := currentArchiveFingerprint(c)
	if err != nil {
		return report, err
	}
	unfinished, err := vaultUnfinished(c)
	if err != nil {
		return report, err
	}
	report.Unfinished = unfinished != vaultFinished
	switch unfinished {
	case vaultResumable:
		report.Next = "harness apply"
	case vaultUndecided:
		report.Next = "harness vault restore ID"
	}
	live, known := history.committed()
	report.CurrentRecorded = known && live.Candidate == current
	for _, r := range history.records {
		report.Versions = append(report.Versions, VaultVersion{ID: r.ID, Time: r.Time, Kind: r.Kind,
			Result: r.Result, Current: report.CurrentRecorded && r.ID == live.ID})
	}
	return report, nil
}

/*
이동한 Vault에 기존 이력을 연결한다. 내용이 이력으로 입증될 때만 디렉터리 이름을 한 번에 바꾼다.
양쪽 이력을 병합하지 않으며 암호문, Runtime, pin은 바꾸지 않는다.
*/
func RelocateVaultHistory(oldPath string) (resultErr error) {
	if !filepath.IsAbs(oldPath) || filepath.Clean(oldPath) != oldPath {
		return errors.New("absolute clean previous Vault path required")
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	lock, err := vaultOperationLock(c)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	if exists(oldPath) {
		return errors.New("a Vault still exists at the previous path; its history stays there")
	}
	from, err := vaultHistoryReadFor(c, oldPath)
	if err != nil {
		return err
	}
	target, err := vaultHistoryDir(c, c.archive)
	if err != nil {
		return err
	}
	if len(from.records) == 0 {
		return errors.New("no Vault history exists for the previous path")
	}
	current, err := currentArchiveFingerprint(c)
	if err != nil {
		return err
	}
	if !from.contains(current) {
		return errors.New("the current Vault is not part of the previous history")
	}
	if err = emptyHistoryRemove(target); err != nil {
		return err
	}
	return os.Rename(from.dir, target)
}

// 첫 저장이 실패하면 빈 디렉터리만 남을 수 있다. 내용이 하나라도 있으면 삭제되지 않으므로 이전을 거부한다.
func emptyHistoryRemove(dir string) error {
	occupied := fmt.Errorf("this Vault already has its own history at %s; histories are not merged", dir)
	for _, path := range []string{filepath.Join(dir, "objects"), filepath.Join(dir, "records"), dir} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return occupied
		}
	}
	return nil
}

func (h vaultHistory) contains(fingerprint string) bool {
	for _, r := range h.records {
		if fingerprint != vaultAbsent && r.Candidate == fingerprint {
			return true
		}
	}
	return false
}

func sameTree(left, right string) (bool, error) {
	before, err := pack(left)
	if err != nil {
		return false, err
	}
	after, err := pack(right)
	return bytes.Equal(before, after), err
}
