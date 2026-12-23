package core

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

/*
최초 설치만 명시적인 원본으로 수행한다.
기존 원본과 키는 덮어쓰지 않으며 이미 초기화된 상태를 apply로 암묵 변환하지 않는다.
*/
func setup(c config, args []string) error {
	if err := setupPrepare(c, args); err != nil {
		return err
	}
	if args[0] == "empty" {
		fmt.Println("EDIT:", c.workspace)
		fmt.Println("PENDING: add a valid capability, then run harness apply")
		return nil
	}
	if err := reconcile(c, "sync"); err != nil {
		return err
	}
	fmt.Println("READY: harness edit; harness apply")
	return status(c)
}

func setupPrepare(c config, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: harness setup SOURCE|empty")
	}
	var alreadyInitialized = exists(c.archive) || exists(c.workspace)
	if alreadyInitialized {
		return errors.New("already initialized; run harness apply")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(c.archive))
	if err != nil || parent != filepath.Dir(c.archive) {
		return errors.New("vault parent missing or unsafe; choose an existing approved HARNESS_VAULT directory")
	}
	if exists(filepath.Join(c.repo, "capability")) || exists(filepath.Join(c.repo, ".runtime")) {
		return errors.New("legacy plaintext; move outside checkout manually")
	}
	if exists(c.runtime) {
		return errors.New("vault missing from initialized state; restore ciphertext instead of reinitializing")
	}
	return setupInitialize(c, args)
}

// 최초 설정은 명시적인 디렉터리 또는 empty만 받는다.
func setupInitialize(c config, args []string) error {
	if len(args) != 1 {
		return errors.New("run harness setup SOURCE or harness setup empty")
	}
	var input = []string{"init"}
	if args[0] != "empty" {
		var from, err = filepath.Abs(args[0])
		if err != nil {
			return err
		}
		input = []string{"copy", from}
	}
	if err := keyGenerate(c); err != nil {
		return err
	}
	return initialize(c, input)
}

// 초기화는 명시적으로 요청해야 한다. 기존 암호문 누락을 초기화로 해석하지 않는다.
func initialize(c config, args []string) (resultErr error) {
	if exists(c.archive) || exists(c.workspace) {
		return errors.New("existing source; refusing initialization")
	}
	if err := keyValidate(c); err != nil {
		return err
	}
	stage, err := stageCreate(c)
	if err != nil {
		return err
	}
	defer cleanupPath(&resultErr, stage)
	root := filepath.Join(stage, "capability")
	if args[0] == "init" {
		if len(args) != 1 {
			return errors.New("unexpected args")
		}
		if err = emptyTree(root); err != nil {
			return err
		}
	} else if err = migrateTree(c, root, args); err != nil {
		return err
	}
	if err = os.Rename(root, c.workspace); err != nil {
		return err
	}
	return writeWorkspaceBase(c, "absent")
}

func emptyTree(root string) error {
	if err := os.Mkdir(root, 0700); err != nil {
		return err
	}
	for _, kind := range []string{"agent", "dag", "skill", "tool"} {
		if err := os.Mkdir(filepath.Join(root, kind), 0700); err != nil {
			return err
		}
	}
	return nil
}

// 최초 설치에서만 명시적 외부 디렉터리를 복사한다.
func migrateTree(c config, root string, args []string) error {
	if len(args) != 2 || args[0] != "copy" {
		return errors.New("explicit source directory required")
	}
	var from = args[1]
	if !filepath.IsAbs(from) || inside(c.repo, from) || inside(c.state, from) {
		return errors.New("unsafe source path")
	}
	var real, err = filepath.EvalSymlinks(from)
	if err != nil {
		return err
	}
	if real != from {
		return errors.New("symlink source")
	}
	return copyTree(from, root)
}

func stageCreate(c config) (string, error) {
	// 이전 비정상 종료의 평문 후보는 작업 잠금 안에서 제거한다.
	if err := stageCleanup(c); err != nil {
		return "", err
	}
	return os.MkdirTemp(c.state, "stage-")
}

// os.MkdirTemp가 만든 이름만 임시 작업으로 인정한다.
var stageNamePattern = regexp.MustCompile(`^stage-([a-z]+-)*[0-9]+$`)

/*
잠금을 잡은 상태 디렉터리의 직접 자식만 검사한다.
상태 경로를 패턴으로 해석하지 않으며 링크, 일반 파일, 비슷한 이름은 보존한다.
*/
func stageCleanup(c config) error {
	entries, err := os.ReadDir(c.state)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !stageNamePattern.MatchString(entry.Name()) {
			continue
		}
		if err = os.RemoveAll(filepath.Join(c.state, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func materialize(c config, root string) ([]byte, error) {
	if exists(c.workspace) {
		if err := privateDir(c.workspace); err != nil {
			return nil, err
		}
		if err := copyTree(c.workspace, root); err != nil {
			return nil, err
		}
		return pack(root)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		return nil, err
	}
	if err := decrypt(c, root); err != nil {
		return nil, err
	}
	return pack(root)
}

/*
lock과 sync는 동일한 검증 경로를 사용한다.
plan은 영속 원본을 변경하지 않으며 임시 평문 정리 실패도 보고한다.
*/
func reconcile(c config, cmd string) error {
	return reconcileFormat(c, cmd, false)
}

func reconcileFormat(c config, cmd string, jsonOutput bool) error {
	return reconcileWithOptions(c, cmd, false, ReconcileRequest{JSON: jsonOutput}, false)
}

func reconcileWithOptions(
	c config, cmd string, quiet bool, req ReconcileRequest, deferMCPConflicts bool,
) (resultErr error) {
	if cmd != "plan" && cmd != "sync" && cmd != "lock" && cmd != "unlock" {
		return errors.New("unknown command")
	}
	if !exists(c.archive) && !exists(c.workspace) {
		return errors.New("no capability initialized; run harness setup or restore missing vault")
	}
	if err := keyValidate(c); err != nil {
		return err
	}
	if err := vaultPrepare(c, cmd == "plan"); err != nil {
		return err
	}
	if cmd == "unlock" && exists(c.workspace) {
		if _, err := checkWorkspaceBase(c); err != nil {
			return err
		}
		if !quiet {
			fmt.Println("EDIT:", c.workspace)
		}
		return nil
	}
	if cmd == "lock" && !exists(c.workspace) {
		if !exists(c.archive) {
			return errors.New("missing source")
		}
		return nil
	}
	var editing = exists(c.workspace)
	var archiveBase string
	var err error
	if editing {
		archiveBase, err = checkWorkspaceBase(c)
	} else {
		archiveBase, err = currentArchiveFingerprint(c)
	}
	if err != nil {
		return err
	}
	stage, err := stageCreate(c)
	if err != nil {
		return err
	}
	defer cleanupPath(&resultErr, stage)
	if err = prepareValidators(&c, stage); err != nil {
		return err
	}
	root := filepath.Join(stage, "capability")
	before, err := materialize(c, root)
	if err != nil {
		return err
	}
	// 지문을 읽은 뒤 다른 상태가 저장했다면 배포 기록의 암호문과 내용이 서로 다른 Vault를 가리키게 된다.
	if !editing && verifyArchiveFingerprint(c, archiveBase) != nil {
		return errors.New("vault changed while it was being read; retry")
	}
	// 관계와 계약 오류는 편집본에서 고칠 수 있어야 하므로 열 때는 안전한 구조만 확인한다.
	if err = validateStructure(root); err != nil {
		return err
	}
	if cmd != "unlock" {
		if err = catalogValidate(c, root); err != nil {
			return err
		}
	}
	if cmd == "unlock" {
		if err = verifyArchiveFingerprint(c, archiveBase); err != nil {
			return err
		}
		if err = os.Rename(root, c.workspace); err != nil {
			return err
		}
		if err = writeWorkspaceBase(c, archiveBase); err != nil {
			return err
		}
		if !quiet {
			fmt.Println("EDIT:", c.workspace)
		}
		return nil
	}
	after, err := pack(root)
	if err != nil {
		return err
	}
	if cmd == "lock" {
		// 외부 스킬을 합치기 전의 원본만 저장하되 배포와 같은 전체 그래프로 검증한다.
		if _, _, err = deploymentNodes(c, root); err != nil {
			return err
		}
		_, err = lockCommit(c, stage, before, after)
		return err
	}
	changed := !bytes.Equal(before, after)
	if editing {
		changed, err = archiveChanged(c, filepath.Join(stage, "compare"), after)
		if err != nil {
			return err
		}
	}
	nodes, sources, err := deploymentNodes(c, root)
	if err != nil {
		return err
	}
	return deploy(c, deployment{
		stage: stage, root: root, nodes: nodes, sources: sources, plain: after, before: before,
		changed: changed, plan: cmd == "plan", editing: editing, jsonOutput: req.JSON, verbose: req.Verbose,
		archiveBase: archiveBase, skipProviders: req.SkipProviders, deferMCPConflicts: deferMCPConflicts,
		claudeProject: req.ClaudeProject,
	})
}

// 미리보기는 중단된 저장을 마무리하지 않는다. 실제 apply가 이력 때문에 막힐 상태면 같은 이유로 중단한다.
func vaultPrepare(c config, plan bool) error {
	if !plan {
		return vaultRecover(c)
	}
	unfinished, err := vaultUnfinished(c)
	switch {
	case err != nil:
		return err
	case unfinished == vaultUndecided:
		return errVaultUndecided
	case unfinished == vaultResumable && exists(c.workspace):
		return errors.New("an interrupted Vault save must be finished; run harness apply")
	}
	return nil
}

// Source를 임시 후보에 투영한 뒤 최종 그래프와 모든 계약을 한 번 검증한다.
func deploymentNodes(c config, root string) (map[string]node, map[string]source, error) {
	c.imports = make(map[string]provenance)
	sources, err := sourcesProject(c, root)
	if err != nil {
		return nil, nil, err
	}
	nodes, err := validate(c, root)
	return nodes, sources, err
}

// archive는 Vault 잠금을 놓기 전에 읽은 지문이다. 이후 다른 상태가 저장해도 배포 기록이 섞이지 않는다.
type vaultCommit struct {
	written bool
	archive string
}

/*
편집본의 변경 여부를 확인하고 왕복 검증된 암호문을 먼저 저장한다.
저장 전후 편집본이 달라졌다면 원본을 삭제하지 않는다.
*/
func lockCommit(c config, stage string, before, after []byte) (commit vaultCommit, resultErr error) {
	lock, err := vaultOperationLock(c)
	if err != nil {
		return commit, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	if err = vaultSettle(c, false); err != nil {
		return commit, err
	}
	baseline, err := checkWorkspaceBase(c)
	if err != nil {
		return commit, err
	}
	current, err := pack(c.workspace)
	if err != nil {
		return commit, err
	}
	if !bytes.Equal(before, current) {
		return commit, errors.New("workspace changed; retry after closing editor")
	}
	changed, err := archiveChanged(c, filepath.Join(stage, "previous"), after)
	if err != nil {
		return commit, err
	}
	if changed {
		err = seal(c, after, baseline)
		commit.written = vaultReplaced(err)
	} else {
		err = verifyArchiveFingerprint(c, baseline)
	}
	if err != nil {
		return commit, err
	}
	current, err = pack(c.workspace)
	if err != nil {
		return commit, err
	}
	if !bytes.Equal(before, current) {
		return commit, errors.New("workspace changed during commit; original retained")
	}
	if commit.archive, err = currentArchiveFingerprint(c); err != nil {
		return commit, err
	}
	return commit, workspaceClose(c)
}

/*
일부만 삭제된 편집본이 다음 저장의 입력이 되지 않도록 이름을 먼저 바꾼다.
이후 중단되면 다음 작업의 임시 디렉터리 정리가 남은 평문을 지운다.
*/
func workspaceClose(c config) (resultErr error) {
	closed, err := os.MkdirTemp(c.state, "stage-closed-")
	if err != nil {
		return err
	}
	defer cleanupPath(&resultErr, closed)
	if err = os.Rename(c.workspace, filepath.Join(closed, "capability")); err != nil {
		return err
	}
	return os.Remove(workspaceBasePath(c))
}

func archiveChanged(c config, path string, after []byte) (bool, error) {
	if !exists(c.archive) {
		return true, nil
	}
	if err := os.Mkdir(path, 0700); err != nil {
		return false, err
	}
	if err := decrypt(c, path); err != nil {
		return false, err
	}
	before, err := pack(path)
	return !bytes.Equal(before, after), err
}

// 편집기를 정상 종료한 경우에만 저장과 배포를 진행한다.
// 편집기가 실패하면 복호화된 원본을 유지하여 사용자의 변경을 보호한다.
func edit(c config) error { return editTarget(c, "", true) }

func editTarget(c config, target string, apply bool) error {
	path, err := editorExecutable()
	if err != nil {
		return err
	}
	if err = reconcile(c, "unlock"); err != nil {
		return err
	}
	selected, err := editorTarget(c, target)
	if err != nil {
		return err
	}
	if selected == "" {
		return nil
	}
	cmd := exec.Command(path, selected)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err = cmd.Run(); err != nil {
		return errors.New("editor failed; workspace retained; run harness edit or harness apply")
	}
	if !apply {
		return nil
	}
	return reconcile(c, "sync")
}

func targetValid(target string) bool {
	kind, id, ok := strings.Cut(target, "/")
	return ok && slices.Contains([]string{"agent", "dag", "skill", "tool"}, kind) && idValid(id)
}

func Edit(target string) error { return EditWorkspace(target, true) }

func EditWorkspace(target string, apply bool) error {
	return NewApplication().editWorkspace(target, apply)
}

func (a Application) editWorkspace(target string, apply bool) error {
	if target != "" && !targetValid(target) {
		return errors.New("invalid capability target")
	}
	if target == "" && !terminalInput() {
		return errors.New("non-interactive edit requires kind/id")
	}
	return withInitializedState(func(c config) error {
		c.native, c.version = a.nativeAdapters(), a.version
		return editTarget(c, target, apply)
	})
}

type ReconcileRequest struct {
	Plan, JSON, Verbose bool
	SkipProviders       []string
	ClaudeProject       string
}

func Reconcile(req ReconcileRequest) error {
	return NewApplication().runReconcile(req)
}

func (a Application) runReconcile(req ReconcileRequest) error {
	cmd := "sync"
	if req.Plan {
		cmd = "plan"
	}
	return withInitializedState(func(c config) error {
		c.native, c.version = a.nativeAdapters(), a.version
		return reconcileWithOptions(c, cmd, false, req, true)
	})
}

func Lock() error {
	return withInitializedState(func(c config) error { return reconcile(c, "lock") })
}

// 초기화되지 않은 Vault에는 편집·계획·동기화가 상태를 생성하지 않는다.
func withInitializedState(fn func(config) error) error {
	c, err := loadConfig()
	if err != nil {
		return err
	}
	if !exists(c.archive) && !exists(c.workspace) {
		return errors.New("no initialized capability; run harness setup SOURCE or harness setup empty")
	}
	return withState(false, fn)
}
