package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

const maxNativeFile = 4 << 20

type nativePlan struct {
	binding        nativeBinding
	approval       nativeApproval
	approvals      []nativeApproval
	targets        []nativeBinding
	result         providerSettingsResult
	desired        map[string]json.RawMessage
	directory      os.FileInfo
	before, after  []byte
	owner          nativeOwnership
	ownerRaw       []byte
	legacyOwnerRaw []byte
}

func nativePaths(path string, legacy bool) (root, marker, lock string) {
	root, file := filepath.Dir(path), filepath.Base(path)
	marker = filepath.Join(root, ".harness-"+file+".owner")
	if legacy {
		return root, marker, filepath.Join(root, ".harness-settings.lock")
	}
	return root, marker, filepath.Join(root, ".harness-"+file+".lock")
}

func nativeDirectory(path string) (os.FileInfo, error) {
	var current os.FileInfo
	for dir := path; ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err == nil && !info.IsDir() {
			return nil, errors.New("unsafe or externally managed provider settings directory")
		}
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if dir == path {
			current = info
		}
		if dir == filepath.Dir(dir) {
			return current, nil
		}
	}
}

func nativeWritable(root string) error {
	for dir := root; ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		stat := info.Sys().(*syscall.Stat_t)
		if !info.IsDir() || stat.Uid != uint32(os.Getuid()) ||
			info.Mode().Perm()&0022 != 0 || syscall.Access(dir, 3) != nil {
			return errors.New("provider settings directory must be owned by the user and writable")
		}
		return nil
	}
}

func readNativeFile(path string) ([]byte, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, syscall.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("cannot safely open provider settings or ownership file")
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || stat.Nlink != 1 || stat.Uid != uint32(os.Getuid()) ||
		info.Mode().Perm()&0022 != 0 || info.Size() > maxNativeFile {
		return nil, errors.New("unsafe provider settings or ownership file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxNativeFile+1))
	if len(data) > maxNativeFile {
		return nil, errors.New("provider settings file is too large")
	}
	return data, err
}

func checkNativeLock(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || stat.Nlink != 1 || stat.Uid != uint32(os.Getuid()) {
		return errors.New("unsafe provider settings lock")
	}
	return nil
}

func (p nativePlan) readAndMerge(c config, b nativeBinding, desired map[string]json.RawMessage) (nativePlan, error) {
	root, marker, lock := nativePaths(p.approval.Path, b.LegacyApproval != nil)
	p.binding, p.desired = b, desired
	var err error
	p.directory, err = nativeDirectory(root)
	if err != nil {
		return p, err
	}
	if p.directory == nil && b.File == ".mcp.json" {
		return p, errors.New("Claude project directory does not exist. Select a project with --claude-project")
	}
	if err = checkNativeLock(lock); err != nil {
		return p, err
	}
	p.before, err = readNativeFile(p.approval.Path)
	if err != nil {
		return p, err
	}
	identity := hashBytes([]byte(c.repo + "\n" + c.state + "\n" + c.archive))
	p.owner, p.ownerRaw, err = readNativeOwnership(marker, identity, p.before)
	if err != nil {
		return p, err
	}
	if b.LegacyApproval != nil {
		if err = p.readLegacyClaudeOwner(root); err != nil {
			return p, err
		}
	}
	if p.owner.pendingUncertain(p.before) {
		return p, errors.New("provider settings changed after an interrupted apply; ownership could not be verified")
	}
	input := p.mergeInput()
	input.PreserveKey = func(key string) { p.result.PreservedKeys = append(p.result.PreservedKeys, key) }
	p.after, p.result.Keys, err = b.Merge(input, desired)
	if err != nil {
		return p, err
	}
	p.result.Result = "UP_TO_DATE"
	if len(p.result.Keys) != 0 {
		if len(p.after) > maxNativeFile {
			return p, errors.New("provider settings candidate is too large")
		}
		if _, _, err = p.pendingOwnership(); err != nil {
			return p, err
		}
		p.result.Result = "PLANNED"
	}
	if p.result.Result == "PLANNED" || p.owner.pendingApplied(p.before) {
		return p, nativeWritable(root)
	}
	return p, nil
}

func sameNativeDirectory(root string, expected os.FileInfo) bool {
	current, err := nativeDirectory(root)
	return err == nil && current != nil && os.SameFile(current, expected)
}

/*
같은 파일에 대한 다른 Harness 작업을 잠금으로 막고, 편집기처럼 잠금을
공유하지 않는 변경은 승인과 원본을 교체 직전에 다시 읽어 감지한다.
*/
func (p *nativePlan) apply(c config) (resultErr error) {
	repairOwnership := p.result.Result == "UP_TO_DATE" && p.owner.pendingApplied(p.before)
	if p.result.Result != "PLANNED" && !repairOwnership {
		return nil
	}
	root, marker, lockPath := nativePaths(p.approval.Path, p.binding.LegacyApproval != nil)
	if err := nativeWritable(root); err != nil {
		return err
	}
	if _, err := nativeDirectory(root); err != nil {
		return err
	}
	if p.directory == nil {
		if err := os.MkdirAll(root, 0700); err != nil {
			return err
		}
	}
	directory, err := nativeDirectory(root)
	if err != nil {
		return err
	}
	if directory == nil || p.directory != nil && !os.SameFile(directory, p.directory) {
		return errors.New("provider settings directory changed; retry harness apply")
	}
	lock, err := openOperationLock(lockPath)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	check := func() error { return p.verify(c, directory, marker, p.before) }
	if err = check(); err != nil {
		return err
	}
	if repairOwnership {
		return p.finishOwnership(marker, check)
	}
	if p.binding.LegacyApproval != nil {
		if err = p.revalidateLegacy(); err != nil {
			return err
		}
	}
	if p.before != nil {
		p.result.Backup, err = backupNativeFile(p.approval.Path, p.before)
		if err != nil {
			return err
		}
	}
	if err = p.prepareOwnership(marker, check); err != nil {
		return err
	}
	if err = atomicWriteChecked(p.approval.Path, p.after, check); err != nil {
		p.result.Written = errors.Is(err, errAtomicWriteDurability)
		return err
	}
	p.result.Written = true
	if err = p.finishOwnership(marker, func() error {
		return p.verify(c, directory, marker, p.after)
	}); err != nil {
		return err
	}
	p.result.Result = "APPLIED"
	return nil
}

func (p nativePlan) revalidateLegacy() error {
	input := p.mergeInput()
	after, keys, err := p.binding.Merge(input, p.desired)
	if err != nil || !bytes.Equal(after, p.after) || !slices.Equal(keys, p.result.Keys) {
		return errors.Join(err, errors.New("Claude callback source changed since planning"))
	}
	return nil
}

func (p nativePlan) mergeInput() NativeMerge {
	return NativeMerge{Before: p.before, Path: p.approval.Path, Legacy: p.approval.Legacy,
		Owned: p.owner.Settings, PreviousMCP: p.owner.MCP}
}

func (p nativePlan) verify(c config, directory os.FileInfo, marker string, expected []byte) error {
	root := filepath.Dir(p.approval.Path)
	if !sameNativeDirectory(root, directory) {
		return errors.New("provider settings directory changed; retry harness apply")
	}
	// 구형 기록은 대상 목록에 따라 해석되므로 계획에 사용한 전체 목록으로 다시 읽는다.
	approvals, err := readNativeApprovals(c, p.targets)
	if err != nil || !slices.Equal(p.approvals, approvals) {
		return errors.Join(err, errors.New("provider settings target selection changed; retry harness apply"))
	}
	if err := sameNativeOwnership(marker, p.ownerRaw); err != nil {
		return err
	}
	if p.binding.LegacyApproval != nil {
		if err := sameNativeOwnership(filepath.Join(root, legacyClaudeOwnerFile), p.legacyOwnerRaw); err != nil {
			return err
		}
	}
	current, err := readNativeFile(p.approval.Path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, expected) || (current == nil) != (expected == nil) {
		return errors.New("provider settings changed during apply; retry after saving your edits")
	}
	if !sameNativeDirectory(root, directory) {
		return errors.New("provider settings directory changed; retry harness apply")
	}
	return nil
}

func backupNativeFile(path string, data []byte) (string, error) {
	backup, err := os.CreateTemp(filepath.Dir(path), fmt.Sprintf(".%s.harness-backup-", filepath.Base(path)))
	if err != nil {
		return "", err
	}
	_, err = backup.Write(data)
	if err == nil {
		err = backup.Sync()
	}
	if err = errors.Join(err, backup.Close()); err != nil {
		cleanupPath(&err, backup.Name())
		return "", err
	}
	return backup.Name(), nil
}
