package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type providerStateValue string

const (
	providerBlocked           providerStateValue = "BLOCKED"
	providerConnected         providerStateValue = "CONNECTED"
	providerConflict          providerStateValue = "CONFLICT"
	providerDisabled          providerStateValue = "DISABLED"
	providerDrifted           providerStateValue = "DRIFTED"
	providerMigrationRequired providerStateValue = "MIGRATION_REQUIRED"
	providerPathChanged       providerStateValue = "PATH_CHANGED"
)

type providerOwnership uint8

const (
	providerUnmanaged providerOwnership = iota
	providerCurrent
	providerPrior
)

var providerStateIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

type providerDefinition struct {
	Name       string `json:"name"`
	SkillsPath string `json:"skills_path"`
	Default    bool   `json:"default,omitempty"`
}

type providerCatalog struct {
	Providers []providerDefinition `json:"providers"`
}

/*
Provider 이름과 사용자 경로는 공개 카탈로그 한 곳에서 읽는다.
중복, 경로 이탈, 기본 Provider 누락은 링크를 계산하기 전에 거부한다.
*/
func providerDefinitions(c config) ([]providerDefinition, error) {
	b, err := readRegular(filepath.Join(c.repo, "provider/provider-catalog.json"))
	if err != nil {
		return nil, err
	}
	var catalog providerCatalog
	if err = json.Unmarshal(b, &catalog); err != nil {
		return nil, errors.New("invalid provider catalog")
	}
	seen := map[string]bool{}
	defaults := 0
	for _, provider := range catalog.Providers {
		invalid := !idValid(provider.Name) || seen[provider.Name] || !providerPathValid(provider.SkillsPath)
		if invalid {
			return nil, errors.New("invalid provider catalog")
		}
		seen[provider.Name] = true
		if provider.Default {
			defaults++
		}
	}
	if len(catalog.Providers) == 0 || defaults != 1 {
		return nil, errors.New("invalid provider catalog")
	}
	return catalog.Providers, nil
}

func providerPathValid(path string) bool {
	return safeRelative(path) && strings.HasPrefix(path, ".") && strings.Contains(path, "/")
}

func providerNames(c config) ([]string, string, error) {
	providers, err := providerDefinitions(c)
	if err != nil {
		return nil, "", err
	}
	names := make([]string, 0, len(providers))
	var defaultName string
	for _, provider := range providers {
		names = append(names, provider.Name)
		if provider.Default {
			defaultName = provider.Name
		}
	}
	return names, defaultName, nil
}

func providerDefinitionRead(c config, name string) (providerDefinition, error) {
	providers, err := providerDefinitions(c)
	if err != nil {
		return providerDefinition{}, err
	}
	for _, provider := range providers {
		if provider.Name == name {
			return provider, nil
		}
	}
	return providerDefinition{}, errors.New("unknown provider")
}

func providerLink(c config, name string) (string, error) {
	provider, err := providerDefinitionRead(c, name)
	if err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, provider.SkillsPath), nil
}
func providerMarker(c config, name string) string { return filepath.Join(c.state, "provider-"+name) }
func providerApproved(c config, name string) (bool, error) {
	path := providerMarker(c, name)
	if !exists(path) {
		return false, nil
	}
	b, err := readRegular(path)
	if err != nil {
		return false, err
	}
	if string(b) != "approved\n" {
		return false, errors.New("invalid provider approval")
	}
	return true, nil
}
func providerSafeDir(path string) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if real != path || !info.IsDir() {
		return errors.New("unsafe provider directory")
	}
	return nil
}
func providerIDs(root string) ([]string, error) {
	if root == "" {
		return nil, errors.New("runtime missing")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			ids = append(ids, e.Name())
		}
	}
	return ids, nil
}
func providerOwned(c config, path string) bool {
	return providerOwnershipRead(c, path) == providerCurrent
}
func providerOwnershipRead(c config, path string) providerOwnership {
	target, err := os.Readlink(path)
	if err != nil {
		return providerUnmanaged
	}
	current := filepath.Join(c.runtime, "skills", filepath.Base(path))
	if target == current {
		return providerCurrent
	}
	if providerPriorTarget(c, path, target) {
		return providerPrior
	}
	return providerUnmanaged
}
func providerPriorTarget(c config, path, target string) bool {
	if !filepath.IsAbs(target) || filepath.Clean(target) != target {
		return false
	}
	relative, err := filepath.Rel(filepath.Dir(c.state), target)
	if err != nil {
		return false
	}
	parts := strings.Split(filepath.ToSlash(relative), "/")
	return len(parts) == 4 && providerStateIDPattern.MatchString(parts[0]) &&
		parts[1] == "runtime" && parts[2] == "skills" && parts[3] == filepath.Base(path) &&
		parts[0] != filepath.Base(c.state)
}
func providerLegacy(c config, link string) bool {
	legacy, _ := providerLegacyKind(c, link)
	return legacy
}
func providerLegacyKind(c config, link string) (bool, bool) {
	target, err := os.Readlink(link)
	legacy := err == nil && target == filepath.Join(c.runtime, "skills")
	return legacy, os.IsNotExist(err)
}
func providerState(c config, name string) (providerStateValue, error) {
	definition, err := providerDefinitionRead(c, name)
	if err != nil {
		return "", err
	}
	link, err := providerLink(c, name)
	if err != nil {
		return "", err
	}
	approved, err := providerApproved(c, name)
	if err != nil {
		return "", err
	}
	move, err := providerMoveRead(c, definition)
	// 이전 경로의 접근이 남았거나 확인할 수 없으면 해제나 연결 완료로 판정하지 않는다.
	// 한 Provider의 기록 오류로 다른 Provider의 상태까지 숨기지 않도록 해당 행에만 표시한다.
	legacy, missing := providerLegacyKind(c, link)
	if err != nil || move.moved() && (approved || legacy || move.linked) {
		return providerPathChanged, nil
	}
	if !approved && !legacy {
		if missing {
			return providerDisabled, nil
		}
		// 다른 경로에서 0.0.7로 해제한 뒤 카탈로그가 돌아오면 기록한 경로에 링크가 남을 수 있다.
		if linked, err := providerLinked(c, link); move.recorded && (linked || err != nil) {
			return providerPathChanged, nil
		}
		live, liveErr := livePath(c)
		if liveErr != nil || live == "" {
			return providerDisabled, nil
		}
		migration, err := providerMigrationPending(c, link, live)
		if migration {
			return providerMigrationRequired, nil
		}
		return providerDisabled, err
	}
	live, err := livePath(c)
	if err != nil || live == "" {
		return providerBlocked, nil
	}
	if legacy {
		if providerSafeDir(filepath.Dir(link)) != nil {
			return providerConflict, nil
		}
		return providerConnected, nil
	}
	state, err := providerInspect(c, link, live)
	return state, err
}
func providerMigrationPending(c config, link, live string) (bool, error) {
	if providerSafeDir(link) != nil {
		return false, nil
	}
	ids, err := providerIDs(live)
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		if providerOwnershipRead(c, filepath.Join(link, id)) == providerPrior {
			return true, nil
		}
	}
	return false, nil
}
func providerInspect(c config, link, root string) (providerStateValue, error) {
	ids, err := providerIDs(root)
	if err != nil {
		return "", err
	}
	state, _, err := inspectProviderIDs(c, link, ids)
	return state, err
}

func inspectProviderIDs(c config, link string, ids []string) (providerStateValue, []string, error) {
	if !exists(link) {
		return providerDrifted, nil, nil
	}
	if providerLegacy(c, link) {
		return providerConnected, nil, providerSafeDir(filepath.Dir(link))
	}
	if providerSafeDir(link) != nil {
		return providerConflict, nil, nil
	}
	state := providerConnected
	var conflicts []string
	for _, id := range ids {
		path := filepath.Join(link, id)
		_, err := os.Lstat(path)
		switch {
		case os.IsNotExist(err):
			state = providerDrifted
		case err != nil:
			return "", nil, err
		case !providerOwned(c, path):
			conflicts = append(conflicts, id)
		}
	}
	if len(conflicts) > 0 {
		return providerConflict, conflicts, nil
	}
	stale, err := providerStale(c, link, ids)
	if len(stale) > 0 {
		state = providerDrifted
	}
	return state, nil, err
}
func providerStale(c config, link string, ids []string) ([]string, error) {
	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	entries, err := os.ReadDir(link)
	if err != nil {
		return nil, err
	}
	var stale []string
	for _, e := range entries {
		p := filepath.Join(link, e.Name())
		managed := providerOwned(c, p)
		if !wanted[e.Name()] && managed {
			stale = append(stale, p)
		}
	}
	return stale, nil
}

/*
기존 Provider 디렉터리를 보존하고 현재 Runtime을 가리키는 링크만 관리한다.
동일 ID 충돌은 어떤 링크도 변경하기 전에 검사한다.
*/
func connect(c config, args []string) error {
	if len(args) != 1 {
		return errors.New("provider name required")
	}
	name := args[0]
	live, err := livePath(c)
	if err != nil || live == "" {
		return errors.New("run harness apply first")
	}
	definition, err := providerDefinitionRead(c, name)
	if err != nil {
		return err
	}
	link, err := providerLink(c, name)
	if err != nil {
		return err
	}
	target := providerTarget{name, link, definition.SkillsPath}
	ids, err := providerIDs(live)
	if err != nil {
		return err
	}
	row := checkProvider(c, target, ids, providerRuntimeNodes(live))
	if row.Result != "READY" {
		return errors.New(row.diagnostic())
	}
	if err = providerApprove(c, definition); err != nil {
		return err
	}
	if err = providerReconcile(c, []providerTarget{target}); err != nil {
		return err
	}
	fmt.Println("CONNECTED:", name)
	return nil
}
func providerRuntimeNodes(live string) map[string]node {
	data, err := readRegular(filepath.Join(live, runtimeGraphFile))
	if err != nil {
		return nil
	}
	nodes, _ := graphRuntimeNodes(data)
	return nodes
}

func providerApply(c config, link string, ids []string) (changed bool, resultErr error) {
	if err := providerPathReady(c, link); err != nil {
		return changed, err
	}
	state, _, err := inspectProviderIDs(c, link, ids)
	if err != nil {
		return changed, err
	}
	if state == providerConflict {
		return changed, errors.New("provider skill paths changed after preflight")
	}
	if state == providerConnected {
		return changed, nil
	}
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		return changed, err
	}
	if err := providerSafeDir(filepath.Dir(link)); err != nil {
		return changed, err
	}
	if err := os.MkdirAll(link, 0700); err != nil {
		return changed, err
	}
	if err := providerSafeDir(link); err != nil {
		return changed, err
	}
	for _, id := range ids {
		added, err := providerAdd(c, link, id)
		if err != nil {
			return changed, err
		}
		changed = changed || added
	}
	stale, err := providerStale(c, link, ids)
	if err != nil {
		return changed, err
	}
	for _, path := range stale {
		if err = providerRemove(c, path); err != nil {
			return changed, err
		}
		changed = true
	}
	state, _, err = inspectProviderIDs(c, link, ids)
	if err != nil {
		return changed, err
	}
	if state != providerConnected {
		return changed, errors.New("provider reconciliation incomplete")
	}
	return changed, nil
}
func providerAdd(c config, link, id string) (bool, error) {
	path := filepath.Join(link, id)
	if providerOwned(c, path) {
		return false, nil
	}
	err := os.Symlink(filepath.Join(c.runtime, "skills", id), path)
	return err == nil, err
}
func providerRemove(c config, path string) error {
	if !providerOwned(c, path) {
		return errors.New("provider ownership changed")
	}
	return os.Remove(path)
}

/*
활성화 후 링크 조정에 실패하면 완료한 대상과 남은 대상을 보고한다.
이미 적용된 Runtime과 소유 링크는 다음 apply에서 재사용한다.
*/
func providerReconcile(c config, targets []providerTarget) error {
	_, err := providerReconcileObserved(c, targets)
	return err
}

type providerLinkProgress struct {
	Changed   bool     `json:"changed"`
	Completed []string `json:"completed,omitempty"`
	Failed    string   `json:"failed,omitempty"`
	Pending   []string `json:"pending,omitempty"`
}

func providerReconcileObserved(c config, targets []providerTarget) (providerLinkProgress, error) {
	var progress providerLinkProgress
	if len(targets) == 0 {
		return progress, nil
	}
	live, err := livePath(c)
	if err != nil {
		return progress, err
	}
	ids, err := providerIDs(live)
	if err != nil {
		return progress, err
	}
	for i, target := range targets {
		changed, err := false, providerPathAdopt(c, target)
		if err == nil {
			changed, err = providerApply(c, target.link, ids)
		}
		progress.Changed = progress.Changed || changed
		if err != nil {
			progress.Failed, progress.Pending = target.name, providerTargetNames(targets[i+1:])
			return progress, fmt.Errorf("provider sync completed=%v failed=%s pending=%v: %s; retry harness apply",
				progress.Completed, progress.Failed, progress.Pending, PublicError(err))
		}
		progress.Completed = append(progress.Completed, target.name)
	}
	return progress, nil
}

func providerTargetNames(targets []providerTarget) []string {
	names := make([]string, 0, len(targets))
	for _, target := range targets {
		names = append(names, target.name)
	}
	return names
}

/*
승인된 연결만 해제한다. 외부 파일과 디렉터리는 제거하지 않는다.
승인 당시 경로와 현재 경로를 모두 정리한 뒤에만 승인과 경로 기록을 지운다.
*/
func providerDisconnect(c config, name string) error {
	definition, err := providerDefinitionRead(c, name)
	if err != nil {
		return err
	}
	link, err := providerLink(c, name)
	if err != nil {
		return err
	}
	approved, err := providerApproved(c, name)
	if err != nil {
		return err
	}
	move, err := providerMoveRead(c, definition)
	if err != nil {
		return err
	}
	if err = move.release(c); err != nil {
		return err
	}
	// 경로 기록은 과거 승인의 근거다. 승인 파일만 지워졌어도 소유 링크를 해제할 수 있다.
	if err = providerDetach(c, link, approved || move.recorded); err != nil {
		return fmt.Errorf("skills path %s was not released: %s; existing approval is unchanged",
			definition.SkillsPath, PublicError(err))
	}
	for _, path := range []string{providerMarker(c, name), providerPathFile(c, name)} {
		if err = os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
func providerDetach(c config, link string, approved bool) error {
	if providerLegacy(c, link) {
		if err := providerSafeDir(filepath.Dir(link)); err != nil {
			return err
		}
		return os.Remove(link)
	}
	if !exists(link) {
		return nil
	}
	if !approved {
		return errors.New("unmanaged provider path")
	}
	if err := providerSafeDir(link); err != nil {
		return err
	}
	stale, err := providerStale(c, link, nil)
	if err != nil {
		return err
	}
	for _, path := range stale {
		if err = providerRemove(c, path); err != nil {
			return err
		}
	}
	return nil
}

func Connect(name string) error {
	return withState(false, func(c config) error {
		if _, err := providerDefinitionRead(c, name); err != nil {
			return err
		}
		return connect(c, []string{name})
	})
}

func Disconnect(name string) error {
	return withState(false, func(c config) error {
		if _, err := providerDefinitionRead(c, name); err != nil {
			return err
		}
		return providerDisconnect(c, name)
	})
}

func ReadProviders(name string) ([]ProviderStatus, error) {
	c, err := loadConfig()
	if err != nil {
		return nil, err
	}
	if name != "" {
		if _, err = providerDefinitionRead(c, name); err != nil {
			return nil, err
		}
	}
	return providerStatusRows(c, name)
}

func ProviderNames() ([]string, error) {
	c, err := loadConfig()
	if err != nil {
		return nil, err
	}
	names, _, err := providerNames(c)
	return names, err
}
