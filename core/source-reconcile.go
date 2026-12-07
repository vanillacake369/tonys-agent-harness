package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type source struct {
	URL           string            `json:"url"`
	Revision      string            `json:"rev"`
	Path          string            `json:"path"`
	ID            string            `json:"id"`
	Collection    bool              `json:"collection,omitempty"`
	Phases        map[string]string `json:"phases"`
	SelectByPhase bool              `json:"select_by_phase,omitempty"`
	ReviewedTree  string            `json:"reviewed_tree_sha256,omitempty"`
}

// Source 투영기가 생성한 출처를 Runtime에 기록한다.
type provenance struct {
	Source   string `json:"source"`
	Revision string `json:"revision"`
	Path     string `json:"path"`
	Content  string `json:"content_sha256"`
	Hash     string `json:"hash,omitempty"`
}

var revisionPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
var githubURLPattern = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
var sourceCacheNamePattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

const (
	sourceRegistryFile       = ".harness-sources.json"
	legacySourceRegistryFile = "source/registry-sources.json"
)

type sourceRegistry struct {
	path string
	data []byte
	dual bool
}

type SourceCachePruneResult struct {
	Plan    bool  `json:"plan"`
	Removed int   `json:"removed"`
	Bytes   int64 `json:"bytes"`
}

func sourcesRead(c config) (map[string]source, error) {
	registry, err := sourceRegistryRead(c.repo)
	if err != nil {
		return nil, err
	}
	return registry.parse()
}

/*
구 바이너리도 읽을 수 있도록 기존 경로를 유지한다.
두 파일이 다르면 한쪽을 선택하거나 병합하지 않고 중단한다.
*/
func sourceRegistryRead(repo string) (sourceRegistry, error) {
	current := filepath.Join(repo, sourceRegistryFile)
	data, err := readRegular(current)
	if err != nil && !os.IsNotExist(err) {
		return sourceRegistry{}, err
	}
	hasCurrent := err == nil
	legacy := filepath.Join(repo, legacySourceRegistryFile)
	parent, err := os.Lstat(filepath.Dir(legacy))
	if err != nil && !os.IsNotExist(err) {
		return sourceRegistry{}, err
	}
	if err == nil && !parent.IsDir() {
		return sourceRegistry{}, errors.New("unsafe source registry directory")
	}
	oldData, err := readRegular(legacy)
	if os.IsNotExist(err) {
		if hasCurrent {
			return sourceRegistry{path: current, data: data}, nil
		}
		return sourceRegistry{}, nil
	}
	if err != nil {
		return sourceRegistry{}, err
	}
	if !hasCurrent {
		return sourceRegistry{path: legacy, data: oldData}, nil
	}
	if !bytes.Equal(data, oldData) {
		return sourceRegistry{}, errors.New("conflicting source registries: " +
			sourceRegistryFile + " and " + legacySourceRegistryFile)
	}
	return sourceRegistry{path: current, data: data, dual: true}, nil
}

func sourceRegistryForPin(repo string) (sourceRegistry, error) {
	registry, err := sourceRegistryRead(repo)
	if err != nil {
		return sourceRegistry{}, err
	}
	if registry.dual {
		return sourceRegistry{}, errors.New("two source registries exist; " +
			"keep only the registry path for the installed binary before pinning")
	}
	return registry, nil
}

func (r sourceRegistry) parse() (map[string]source, error) {
	if r.path == "" {
		return map[string]source{}, nil
	}
	var sources map[string]source
	if err := json.Unmarshal(r.data, &sources); err != nil || sources == nil {
		return nil, errors.New("invalid source catalog")
	}
	for name, s := range sources {
		var invalid = !idValid(name) || !idValid(s.ID) || !safeRelative(s.Path) ||
			(!s.Collection && filepath.Base(s.Path) != s.ID) || !githubURLPattern.MatchString(s.URL) ||
			!s.validSelection()
		if invalid {
			return nil, errors.New("invalid source catalog")
		}
		if s.Revision != "" && !s.valid() {
			return nil, errors.New("invalid source revision")
		}
		if s.ReviewedTree != "" && (s.Revision == "" || !sourceCacheNamePattern.MatchString(s.ReviewedTree)) {
			return nil, errors.New("invalid reviewed source digest")
		}
	}
	return sources, nil
}

func (s source) valid() bool {
	return revisionPattern.MatchString(s.Revision) && safeRelative(s.Path) && idValid(s.ID)
}

func (s source) validSelection() bool {
	if !s.SelectByPhase {
		return true
	}
	if !s.Collection || len(s.Phases) == 0 {
		return false
	}
	for id, phase := range s.Phases {
		if !idValid(id) || (phase != "pre" && phase != "mid" && phase != "post") {
			return false
		}
	}
	return true
}

// 검토 대상으로 지정한 디렉터리만 archive에 포함해 미선택 파일을 가져오지 않는다.
func (s source) archivePaths() []string {
	if !s.SelectByPhase {
		return []string{s.Path}
	}
	var paths []string
	for _, id := range slices.Sorted(maps.Keys(s.Phases)) {
		paths = append(paths, filepath.ToSlash(filepath.Join(s.Path, id)))
	}
	return paths
}

/*
기존 Git credential helper를 먼저 사용하고, gh가 있으면 GitHub 인증 fallback으로 붙인다.
사용자 전역 Git 설정을 바꾸지 않으며 대화형 인증과 원격 오류 출력은 허용하지 않는다.
*/
func sourceGitOptions() []string {
	var options = []string{"-c", "protocol.allow=never", "-c", "protocol.https.allow=always",
		"-c", "protocol.file.allow=never", "-c", "protocol.ext.allow=never",
		"-c", "core.hooksPath=/dev/null", "-c", "credential.interactive=false"}
	if _, err := exec.LookPath("gh"); err == nil {
		options = append(options, "-c", "credential.helper=!gh auth git-credential")
	}
	return options
}

func sourceGit(args ...string) ([]byte, error) {
	var ctx, cancel = context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var cmd = exec.CommandContext(ctx, "git", append(sourceGitOptions(), args...)...)
	cmd.Env = append(sourceGitEnv(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=Never", "GIT_NO_REPLACE_OBJECTS=1")
	var pipe, err = cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, errors.New("Git executable unavailable")
	}
	var out, readErr = io.ReadAll(io.LimitReader(pipe, maxArchive+1))
	if len(out) > maxArchive || readErr != nil {
		cancel()
		_ = cmd.Wait()
		return nil, errors.New("Git source output exceeded limit or could not be read")
	}
	err = cmd.Wait()
	if err != nil {
		return nil, errors.New("Git source access failed; check gh auth status, Git credentials, and SSO")
	}
	return out, nil
}

// 현재 checkout의 Git 환경이 별도 Source repository를 변경하지 않게 한다.
func sourceGitEnv() []string {
	var env []string
	for _, item := range os.Environ() {
		var key, _, _ = strings.Cut(item, "=")
		if strings.HasPrefix(key, "GIT_") {
			continue
		}
		env = append(env, item)
	}
	return env
}

/*
검토한 커밋의 선택 경로만 개인 임시 공간에 추출한다.
Git checkout/filter/hook 실행 없이 archive를 기존 안전한 unpack으로 처리한다.
*/
func sourceFetch(c config, s source, target string) (resultErr error) {
	if !s.valid() || !s.validSelection() {
		return errors.New("invalid source pin")
	}
	var tmp, err = os.MkdirTemp(c.state, "stage-source-")
	if err != nil {
		return err
	}
	defer cleanupPath(&resultErr, tmp)
	var gitDir = filepath.Join(tmp, "repo")
	if _, err = sourceGit("init", "--bare", gitDir); err != nil {
		return err
	}
	if _, err = sourceGit("-C", gitDir, "fetch", "--no-tags", "--depth=1", "--", s.URL, s.Revision); err != nil {
		return err
	}
	var out, verifyErr = sourceGit("-C", gitDir, "rev-parse", "FETCH_HEAD^{commit}")
	if verifyErr != nil || strings.TrimSpace(string(out)) != s.Revision {
		return errors.New("source revision mismatch")
	}
	var args = []string{"-C", gitDir, "archive", "--format=tar", s.Revision, "--"}
	var data, archiveErr = sourceGit(append(args, s.archivePaths()...)...)
	if archiveErr != nil {
		return errors.New("cannot archive selected source path at reviewed revision; check source path and revision")
	}
	var extracted = filepath.Join(tmp, "tree")
	if err = os.Mkdir(extracted, 0700); err != nil {
		return err
	}
	if err = unpackGitArchive(data, extracted, s.Revision); err != nil {
		return err
	}
	var selected = filepath.Join(extracted, s.Path)
	if err = sourceValidate(c, s, selected); err != nil {
		return err
	}
	return copyTree(selected, target)
}

// 컬렉션의 각 항목을 별도 Skill로 검증하며 임의 스크립트는 실행하지 않는다.
func sourceValidate(c config, s source, root string) error {
	if !s.Collection {
		return sourceValidateSkill(c, root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return errors.New("empty source collection")
	}
	count := 0
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			continue
		}
		if !entry.IsDir() || !idValid(entry.Name()) {
			return errors.New("invalid source collection entry")
		}
		count++
		if err = sourceValidateSkill(c, filepath.Join(root, entry.Name())); err != nil {
			return err
		}
	}
	if count == 0 {
		return errors.New("empty source collection")
	}
	return nil
}

func sourceValidateSkill(c config, root string) error {
	if exists(filepath.Join(root, "source-provenance.json")) {
		return errors.New("reserved provenance file")
	}
	return contractCheck(c, "skill-validate.sh", root)
}

// Source는 사용자 원본과 분리된 검증 후보에만 투영한다.
func sourcesProject(c config, root string) error {
	var sources, err = sourcesRead(c)
	if err != nil {
		return err
	}
	for name, s := range sources {
		if s.Revision == "" {
			continue
		}
		if err = sourceProject(c, root, name, s); err != nil {
			return fmt.Errorf("source %s projection failed: %s", name, PublicError(err))
		}
	}
	return nil
}

func sourceProject(c config, root, name string, s source) (resultErr error) {
	if !s.Collection {
		target, err := s.importTarget(root, name, s.ID)
		if err != nil {
			return err
		}
		if err = sourceResolve(c, s, target); err != nil {
			return err
		}
		return s.finishImport(c, target, name, s.Path)
	}
	tmp, err := os.MkdirTemp(c.state, "stage-collection-")
	if err != nil {
		return err
	}
	defer cleanupPath(&resultErr, tmp)
	tree := filepath.Join(tmp, "collection")
	if err = sourceResolve(c, s, tree); err != nil {
		return err
	}
	entries, err := os.ReadDir(tree)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			continue
		}
		if !entry.IsDir() || !idValid(entry.Name()) {
			return errors.New("invalid source collection entry")
		}
		target, err := s.importTarget(root, name, entry.Name())
		if err != nil {
			return err
		}
		if err = copyTree(filepath.Join(tree, entry.Name()), target); err != nil {
			return err
		}
		if err = s.finishImport(c, target, name, filepath.ToSlash(filepath.Join(s.Path, entry.Name()))); err != nil {
			return err
		}
	}
	return nil
}

func (s source) importTarget(root, sourceName, original string) (string, error) {
	// 미지정 phase는 기존 Runtime의 호출 이름을 보존한다.
	id := original
	if phase, configured := s.Phases[original]; configured {
		if phase != "pre" && phase != "mid" && phase != "post" {
			return "", fmt.Errorf("invalid import phase for source %s skill %s", sourceName, original)
		}
		id = "skl-" + phase + "-" + original + "-" + sourceName
	}
	if !idValid(id) {
		return "", fmt.Errorf("invalid imported skill ID: %s", id)
	}
	target := filepath.Join(root, "skill", id)
	if exists(target) {
		return "", fmt.Errorf("source ID collision: %s", id)
	}
	return target, nil
}

/*
검토된 Git 원본과 캐시는 그대로 두고 후보의 호출 이름만 변경한다.
이름 변환에 실패하면 후보는 폐기되고 현재 Runtime은 유지된다.
*/
func (s source) finishImport(c config, target, name, path string) error {
	err := validatorRun(c, "python3", "metadata-validate.py",
		"import-name", filepath.Join(target, "SKILL.md"), filepath.Base(path), filepath.Base(target))
	if err != nil {
		return fmt.Errorf("could not set imported name for %s/%s", name, filepath.Base(path))
	}
	return sourceProvenance(c, target, name, s, path)
}

func sourceProvenance(c config, target, name string, s source, path string) error {
	manifest := filepath.Join(target, "source-provenance.json")
	if err := os.Remove(manifest); err != nil && !os.IsNotExist(err) {
		return err
	}
	content, err := digest(target)
	if err != nil {
		return err
	}
	entry := provenance{Source: name, Revision: s.Revision, Path: path, Content: content}
	b, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if err = os.WriteFile(manifest, b, 0600); err != nil {
		return err
	}
	if c.imports != nil {
		c.imports[filepath.Base(target)] = entry
	}
	return nil
}

func pinSource(c config, args []string) (resultErr error) {
	if len(args) != 2 || !revisionPattern.MatchString(args[1]) {
		return errors.New("full reviewed revision required")
	}
	registry, err := sourceRegistryForPin(c.repo)
	if err != nil {
		return err
	}
	sources, err := registry.parse()
	if err != nil {
		return err
	}
	var s, ok = sources[args[0]]
	if !ok {
		return errors.New("unknown source")
	}
	s.Revision = args[1]
	tmp, err := os.MkdirTemp(c.state, "stage-pin-")
	if err != nil {
		return err
	}
	defer cleanupPath(&resultErr, tmp)
	if err = prepareValidators(&c, tmp); err != nil {
		return err
	}
	tree := filepath.Join(tmp, "skill")
	if err = sourceFetch(c, s, tree); err != nil {
		return err
	}
	s.ReviewedTree, err = digest(tree)
	if err != nil {
		return err
	}
	/*
		원격 검토 중 경로 전환 또는 외부 편집이 있었다면 기존 pin을 보존한다.
		캐시 저장 전과 registry의 원자적 교체 직전에 다시 확인한다.
	*/
	checkRegistry := func() error {
		current, err := sourceRegistryRead(c.repo)
		if err != nil {
			return err
		}
		if current.dual || current.path != registry.path || !bytes.Equal(current.data, registry.data) {
			return errors.New("source registry changed during pin; retry after confirming the registry")
		}
		return nil
	}
	if err = checkRegistry(); err != nil {
		return err
	}
	if err = sourceCacheSave(c, s, tree); err != nil {
		return err
	}
	sources[args[0]] = s
	b, err := json.MarshalIndent(sources, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteChecked(registry.path, append(b, '\n'), checkRegistry)
}

func UpdateSource(name, revision string) error {
	if revision == "" {
		c, err := loadConfig()
		if err != nil {
			return err
		}
		return sourceCandidates(c, name)
	}
	if !idValid(name) || !revisionPattern.MatchString(revision) {
		return errors.New("source name and full reviewed SHA required")
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	if _, err = sourceRegistryForPin(c.repo); err != nil {
		return err
	}
	return withState(false, func(c config) error { return pinSource(c, []string{name, revision}) })
}

func ReadSources() ([]SourceStatus, error) {
	c, err := loadConfig()
	if err != nil {
		return nil, err
	}
	return sourceStatusRows(c)
}

/*
후보 조회는 원격 HEAD만 표시한다. 검토한 SHA의 명시적 입력 없이는 pin을 변경하지 않는다.
*/
func sourceCandidates(c config, name string) error {
	if name == "" {
		var rows, err = sourceStatusRows(c)
		if err != nil {
			return err
		}
		for _, row := range rows {
			fmt.Printf("%s pinned=%t revision=%s\n", row.Name, row.Pinned, row.Revision)
		}
		fmt.Println("Next: harness source check NAME")
		return nil
	}
	sources, err := sourcesRead(c)
	if err != nil {
		return err
	}
	s, ok := sources[name]
	if !ok {
		return errors.New("unknown source")
	}
	out, err := sourceGit("ls-remote", "--exit-code", s.URL, "HEAD")
	if err != nil {
		return fmt.Errorf("source %s remote check failed: %s; verify Git credentials and repository access",
			name, PublicError(err))
	}
	fields := strings.Fields(string(out))
	if len(fields) != 2 {
		return errors.New("invalid remote HEAD")
	}
	fmt.Printf("Candidate (unreviewed): %s\nReview before: harness source pin %s %s\n", fields[0], name, fields[0])
	return nil
}

// Cache는 원본이 아니며 검토한 동일 SHA와 digest가 모두 일치할 때만 사용한다.
func sourceCachePath(c config, s source) string {
	key := s.URL + "\n" + s.Revision + "\n" + s.Path + "\n" + s.ID
	if s.Collection {
		key += "\ncollection"
	}
	if s.SelectByPhase {
		key += "\nselected\n" + strings.Join(s.archivePaths(), "\n")
	}
	return filepath.Join(c.state, "source-cache", hashBytes([]byte(key)))
}

func sourceResolve(c config, s source, target string) error {
	cache := sourceCachePath(c, s)
	if !exists(cache) {
		fetch := func(tree string) error { return sourceFetch(c, s, tree) }
		if s.ReviewedTree == "" {
			return fetch(target)
		}
		return sourceSnapshot(c, target, s.ReviewedTree, "", fetch)
	}
	cached, err := sourceCacheDigest(cache)
	if err != nil {
		return err
	}
	copyCached := func(tree string) error { return copyTree(filepath.Join(cache, "skill"), tree) }
	return sourceSnapshot(c, target, s.ReviewedTree, cached, copyCached)
}

// 캐시와 네트워크에서 복사한 후보 자체의 digest를 확인한 뒤 후보 경로를 공개한다.
func sourceSnapshot(c config, target, reviewed, cached string, materialize func(string) error) (resultErr error) {
	stage, err := os.MkdirTemp(c.state, "stage-reviewed-source-")
	if err != nil {
		return err
	}
	defer cleanupPath(&resultErr, stage)
	tree := filepath.Join(stage, "skill")
	if err = materialize(tree); err != nil {
		return err
	}
	if err = verifySourceTree(tree, reviewed, cached); err != nil {
		return err
	}
	if exists(target) {
		return errors.New("source snapshot target already exists")
	}
	return os.Rename(tree, target)
}

func sourceCacheDigest(cache string) (string, error) {
	if err := privateDirCheck(cache); err != nil {
		return "", err
	}
	expected, err := readRegular(filepath.Join(cache, "digest"))
	if err != nil {
		return "", err
	}
	cached := strings.TrimSpace(string(expected))
	if !sourceCacheNamePattern.MatchString(cached) {
		return "", errors.New("invalid source cache digest")
	}
	return cached, nil
}

func verifySourceTree(tree, reviewed, cached string) error {
	actual, err := digest(tree)
	if err != nil {
		return err
	}
	if reviewed != "" && reviewed != actual {
		return errors.New("source tree differs from the reviewed digest")
	}
	if cached != "" && cached != actual {
		return errors.New("source cache integrity failure; remove cache manually")
	}
	return nil
}

func sourceCacheSave(c config, s source, tree string) (resultErr error) {
	var cache = sourceCachePath(c, s)
	if exists(cache) {
		cached, err := sourceCacheDigest(cache)
		if err != nil {
			return err
		}
		return verifySourceTree(filepath.Join(cache, "skill"), s.ReviewedTree, cached)
	}
	var parent = filepath.Dir(cache)
	if err := privateDir(parent); err != nil {
		return err
	}
	var tmp, err = os.MkdirTemp(c.state, "stage-cache-")
	if err != nil {
		return err
	}
	defer cleanupPath(&resultErr, tmp)
	if err = copyTree(tree, filepath.Join(tmp, "skill")); err != nil {
		return err
	}
	content, err := digest(filepath.Join(tmp, "skill"))
	if err != nil {
		return err
	}
	if s.ReviewedTree != "" && content != s.ReviewedTree {
		return errors.New("source tree differs from the reviewed digest")
	}
	if err = os.WriteFile(filepath.Join(tmp, "digest"), []byte(content+"\n"), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, cache)
}

// 현재 registry가 참조하지 않는 immutable cache만 정리한다.
// dry-run은 동일한 경계 검증과 용량 계산을 수행하되 파일을 변경하지 않는다.
func pruneSourceCache(c config, plan bool) (SourceCachePruneResult, error) {
	var result = SourceCachePruneResult{Plan: plan}
	sources, err := sourcesRead(c)
	if err != nil {
		return result, err
	}
	keep := map[string]bool{}
	for _, s := range sources {
		if s.valid() {
			keep[filepath.Base(sourceCachePath(c, s))] = true
		}
	}
	root := filepath.Join(c.state, "source-cache")
	if !exists(root) {
		return result, nil
	}
	if err = privateDir(root); err != nil {
		return result, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return result, err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !sourceCacheNamePattern.MatchString(entry.Name()) {
			return result, errors.New("unsafe source cache entry")
		}
		path := filepath.Join(root, entry.Name())
		if err = privateDir(path); err != nil {
			return result, err
		}
		if keep[entry.Name()] {
			continue
		}
		var size int64
		err = treeWalk(path, func(_ string, info os.FileInfo) error {
			if info.Mode().IsRegular() {
				size += info.Size()
			}
			return nil
		})
		if err != nil {
			return result, err
		}
		result.Removed++
		result.Bytes += size
		if plan {
			continue
		}
		if err = os.RemoveAll(path); err != nil {
			return result, err
		}
	}
	return result, nil
}

func PruneSourceCache(plan bool) (SourceCachePruneResult, error) {
	var result SourceCachePruneResult
	err := withInitializedState(func(c config) error {
		var pruneErr error
		result, pruneErr = pruneSourceCache(c, plan)
		return pruneErr
	})
	return result, err
}
