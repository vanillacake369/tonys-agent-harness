package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

const (
	readyTrue    = "true"
	readyFalse   = "false"
	readyUnknown = "unknown"
)

type VaultRestoreReport struct {
	SchemaVersion     int      `json:"schema_version"`
	Result            string   `json:"result"`
	ID                string   `json:"id"`
	VaultChanged      bool     `json:"vault_changed"`
	RuntimeChanged    bool     `json:"runtime_changed"`
	SourcePinsChanged bool     `json:"source_pins_changed"`
	DeploymentReady   string   `json:"deployment_ready"`
	Comparable        bool     `json:"changes_comparable"`
	Changes           []string `json:"changes"`
	Warnings          []string `json:"warnings"`
}

type vaultRestore struct {
	id     string
	plan   bool
	report *VaultRestoreReport
}

/*
복원은 Vault 파일만 바꾼다. Runtime과 pin은 별도 검토를 거친 apply와 source pin이 바꾼다.
이력이 없는 경로에서는 상태 디렉터리를 만들기 전에 거부한다.
*/
func RestoreVault(id string, plan bool) (VaultRestoreReport, error) {
	report := VaultRestoreReport{SchemaVersion: 1, ID: id, DeploymentReady: readyUnknown,
		Changes: []string{}, Warnings: []string{}}
	c, err := loadConfig()
	if err != nil {
		return report, err
	}
	history, err := vaultHistoryRead(c)
	if err != nil {
		return report, err
	}
	if len(history.records) == 0 {
		return report, errors.New("no Vault history exists for this Vault path")
	}
	if _, err = history.find(id); err != nil {
		return report, err
	}
	err = withState(false, func(c config) error {
		return vaultRestoreRun(c, vaultRestore{id: id, plan: plan, report: &report})
	})
	return report, err
}

func vaultRestoreRun(c config, request vaultRestore) (resultErr error) {
	if exists(c.workspace) {
		return errors.New("workspace is open; save it with harness apply, " +
			"or move it out of the state directory to keep it, then retry")
	}
	if err := keyValidate(c); err != nil {
		return err
	}
	if !request.plan {
		lock, err := vaultOperationLock(c)
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	}
	stage, err := stageCreate(c)
	if err != nil {
		return err
	}
	defer cleanupPath(&resultErr, stage)
	if err = prepareValidators(&c, stage); err != nil {
		return err
	}
	cipher, err := vaultSelect(c, request.id, filepath.Join(stage, "capability"))
	if err != nil {
		return err
	}
	return vaultRestoreApply(c, request, stage, cipher)
}

// 선택한 보관본의 해시, 복호화, 파일 구조를 모두 확인한 뒤에만 현재 파일을 다룬다.
func vaultSelect(c config, id, root string) ([]byte, error) {
	history, err := vaultHistoryRead(c)
	if err != nil {
		return nil, err
	}
	record, err := history.find(id)
	if err != nil {
		return nil, err
	}
	if record.Kind == vaultKindUnverified || record.Candidate == vaultAbsent {
		return nil, fmt.Errorf("history entry %s (%s) has no restorable Vault", id, record.Kind)
	}
	cipher, err := history.objectRead(record.Candidate)
	if err != nil {
		return nil, err
	}
	plain, err := sopsRun(c, cipher, false)
	if err != nil {
		return nil, fmt.Errorf("cannot decrypt %s with the current age key: %w", id, err)
	}
	if err = os.Mkdir(root, 0700); err != nil {
		return nil, err
	}
	if err = unpack(plain, root); err != nil {
		return nil, err
	}
	return cipher, validateStructure(root)
}

func vaultRestoreApply(c config, request vaultRestore, stage string, cipher []byte) error {
	root, report := filepath.Join(stage, "capability"), request.report
	if !request.plan {
		if err := vaultSettle(c, true); err != nil {
			return err
		}
	}
	baseline, err := currentArchiveFingerprint(c)
	if err != nil {
		return err
	}
	previous := filepath.Join(stage, "previous")
	report.Comparable = vaultOpenCurrent(c, previous, baseline) == nil
	same := false
	if report.Comparable {
		if same, err = vaultCompare(previous, root, report); err != nil {
			return err
		}
	}
	report.DeploymentReady, report.Warnings, err = deploymentReadiness(c, root, filepath.Join(stage, "ready"))
	if err != nil {
		return err
	}
	switch {
	case same && baseline != vaultAbsent:
		report.Result = "UP_TO_DATE"
		return nil
	case request.plan:
		report.Result, report.VaultChanged = "PLANNED", true
		return nil
	}
	err = vaultReplace(c, vaultReplacement{kind: vaultKindRestore, baseline: baseline, cipher: cipher,
		currentReadable: report.Comparable})
	report.VaultChanged = vaultReplaced(err)
	if err != nil {
		report.Result = "INCOMPLETE"
		return err
	}
	report.Result = "RESTORED"
	return nil
}

// 파일이 없으면 빈 원본과 비교한다. 읽을 수 없는 원본은 비교하지 않고 바이트만 보존한다.
func vaultOpenCurrent(c config, root, fingerprint string) error {
	if fingerprint == vaultAbsent {
		return emptyTree(root)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		return err
	}
	return decrypt(c, root)
}

func vaultCompare(previous, selected string, report *VaultRestoreReport) (bool, error) {
	before, err := localInventory(previous)
	if err != nil {
		return false, err
	}
	after, err := localInventory(selected)
	if err != nil {
		return false, err
	}
	for _, change := range inventoryDiff(before, after).Details {
		report.Changes = append(report.Changes, change.Action+" "+change.ID)
	}
	return sameTree(previous, selected)
}

// 저장 원본의 종류와 ID별 내용을 비교한다. 이전 버전은 현재 계약을 통과하지 못할 수 있어 해석하지 않는다.
func localInventory(root string) (map[string]string, error) {
	result := map[string]string{}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			result[entry.Name()], err = entryDigest(filepath.Join(root, entry.Name()), false)
		} else {
			err = kindInventory(root, entry.Name(), result)
		}
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func kindInventory(root, kind string, result map[string]string) error {
	entries, err := os.ReadDir(filepath.Join(root, kind))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		content, err := entryDigest(filepath.Join(root, kind, entry.Name()), entry.IsDir())
		if err != nil {
			return err
		}
		result[kind+"/"+entry.Name()] = content
	}
	return nil
}

func entryDigest(path string, directory bool) (string, error) {
	if directory {
		return digest(path)
	}
	data, err := readRegular(path)
	return hashBytes(data), err
}

/*
배포를 막을 오류를 첫 오류에서 멈추지 않고 모은다. 네트워크에는 접근하지 않는다.
캐시에 없는 Source의 내용은 확인할 수 없으므로 다른 오류가 없으면 unknown으로 둔다.
true도 관계와 계약 검증만 뜻하며 Provider 충돌은 apply --dry-run에서 확인한다.
*/
func deploymentReadiness(c config, selected, root string) (string, []string, error) {
	if err := copyTree(selected, root); err != nil {
		return "", nil, err
	}
	var invalid []string
	if err := catalogValidate(c, root); err != nil {
		invalid = append(invalid, PublicError(err))
	}
	c.imports = map[string]provenance{}
	uncached, problems := cachedSourcesProject(c, root)
	invalid = append(invalid, problems...)
	jobs, err := nodeJobs(root)
	if err != nil {
		invalid = append(invalid, PublicError(err))
	}
	nodes := map[string]node{}
	for _, result := range nodeResults(c, root, jobs) {
		nodes[result.name] = result.node
		if result.err != nil {
			invalid = append(invalid, result.name+": "+PublicError(result.err))
		}
	}
	missing, relations := relationProblems(nodes)
	invalid = append(invalid, relations...)
	if len(nodes) == 0 {
		invalid = append(invalid, "empty capability tree")
	}
	warnings := append(append([]string{}, invalid...), missing...)
	for _, name := range uncached {
		warnings = append(warnings, "source "+name+" is not cached; its content was not checked")
	}
	slices.Sort(warnings)
	switch {
	case len(invalid) != 0 || len(missing) != 0 && len(uncached) == 0:
		return readyFalse, warnings, nil
	case len(uncached) != 0:
		return readyUnknown, warnings, nil
	}
	return readyTrue, warnings, nil
}

func cachedSourcesProject(c config, root string) (uncached, problems []string) {
	sources, err := sourcesRead(c)
	if err != nil {
		return nil, []string{PublicError(err)}
	}
	for name, s := range sources {
		if s.Revision == "" {
			continue
		}
		if !exists(sourceCachePath(c, s)) {
			uncached = append(uncached, name)
			continue
		}
		if err = sourceProject(c, root, name, s); err != nil {
			problems = append(problems, "source "+name+": "+PublicError(err))
		}
	}
	return uncached, problems
}

// 없는 참조만 Source 확보로 해결될 수 있다. 종류 위반, 중복, 순환은 항상 배포를 막는다.
func relationProblems(nodes map[string]node) (missing, invalid []string) {
	for id, n := range nodes {
		known := n
		known.Requires = slices.DeleteFunc(slices.Clone(n.Requires), func(ref string) bool {
			_, ok := nodes[ref]
			return !ok
		})
		known.Hints = slices.DeleteFunc(slices.Clone(n.Hints), func(ref string) bool {
			_, ok := nodes[ref]
			return !ok
		})
		if len(known.Requires)+len(known.Hints) != len(n.Requires)+len(n.Hints) {
			missing = append(missing, id+": references a capability that is not available")
		}
		if err := relationTypesValidate(known, nodes); err != nil {
			invalid = append(invalid, id+": "+err.Error())
		}
	}
	if err := cyclesValidate(nodes); err != nil {
		invalid = append(invalid, err.Error())
	}
	return missing, invalid
}
