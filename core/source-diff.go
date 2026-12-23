package core

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type SourceSkillChange struct {
	ID        string   `json:"id"`
	RuntimeID string   `json:"runtime_id"`
	Action    string   `json:"action"`
	Files     []string `json:"files"`
}

type SourceDiffReport struct {
	SchemaVersion int    `json:"schema_version"`
	Name          string `json:"name"`
	From          string `json:"from"`
	To            string `json:"to"`
	// SHA가 달라도 선택한 스킬의 파일이 같으면 false다.
	ContentChanged bool                `json:"content_changed"`
	Skills         []SourceSkillChange `json:"skills"`
	Missing        []string            `json:"missing_paths"`
	Collisions     []string            `json:"id_collisions"`
	// 활성 세대를 읽지 못하면 충돌 목록이 비어 있어도 확인한 것이 아니다.
	CollisionsChecked bool `json:"collisions_checked"`
}

// 스킬 ID마다 파일 경로와 내용 지문을 담는다. 지문에는 실행 비트를 포함한다.
type sourceTree map[string]map[string]string

/*
작업 잠금을 잡아 다른 작업이 임시 파일을 지우지 않게 한다.
외부 스크립트를 실행하지 않으며 pin, 캐시, 이력, Runtime은 바꾸지 않는다.
*/
func DiffSource(name, revision string) (SourceDiffReport, error) {
	report := SourceDiffReport{SchemaVersion: 1, Name: name, To: revision, Skills: []SourceSkillChange{},
		Missing: []string{}, Collisions: []string{}}
	if !idValid(name) || !revisionPattern.MatchString(revision) {
		return report, errors.New("source name and full SHA required")
	}
	c, err := loadConfig()
	if err != nil {
		return report, err
	}
	sources, err := sourcesRead(c)
	if err != nil {
		return report, err
	}
	s, ok := sources[name]
	if !ok {
		return report, errors.New("unknown source")
	}
	report.From = s.Revision
	return report, withState(false, func(c config) error { return sourceCompare(c, s, &report) })
}

func sourceCompare(c config, s source, report *SourceDiffReport) (resultErr error) {
	stage, err := stageCreate(c)
	if err != nil {
		return err
	}
	defer cleanupPath(&resultErr, stage)
	before := sourceTree{}
	if s.Revision != "" {
		cached := exists(sourceCachePath(c, s))
		before, _, err = sourceTreeRead(c, s, filepath.Join(stage, "before"))
		if err != nil && !cached {
			return fmt.Errorf("pinned commit cannot be read; it is not cached and may no longer exist: %w", err)
		}
		if err != nil {
			return fmt.Errorf("cached copy of the pinned commit cannot be used: %w", err)
		}
	}
	candidate := s
	candidate.Revision, candidate.ReviewedTree = report.To, ""
	after, missing, err := sourceTreeRead(c, candidate, filepath.Join(stage, "after"))
	if err != nil {
		return err
	}
	report.Missing = append(report.Missing, missing...)
	if report.Skills, err = sourceTreeDiff(s, report.Name, before, after); err != nil {
		return err
	}
	report.ContentChanged = len(report.Skills) != 0
	return sourceCollisions(c, s, after, report)
}

// 가져오기와 달리 없는 선택 경로를 실패로 끝내지 않고 돌려준다. 고정한 커밋은 검증된 캐시를 먼저 쓴다.
func sourceTreeRead(c config, s source, dir string) (tree sourceTree, missing []string, err error) {
	if err = os.Mkdir(dir, 0700); err != nil {
		return nil, nil, err
	}
	root := filepath.Join(dir, "tree")
	if exists(sourceCachePath(c, s)) {
		if err = sourceResolve(c, s, root); err != nil {
			return nil, nil, err
		}
		tree, err = sourceTreeIndex(s, root)
		return tree, nil, err
	}
	gitDir := filepath.Join(dir, "repo")
	if err = sourceRepository(s, gitDir); err != nil {
		return nil, nil, err
	}
	present, missing, err := sourcePaths(s, gitDir)
	if err != nil || len(present) == 0 {
		return sourceTree{}, missing, err
	}
	if err = sourceExtract(s, gitDir, root, present); err != nil {
		return nil, nil, err
	}
	tree, err = sourceTreeIndex(s, filepath.Join(root, s.Path))
	return tree, missing, err
}

func sourcePaths(s source, gitDir string) (present, missing []string, err error) {
	args := []string{"-C", gitDir, "ls-tree", "-z", "-d", "--name-only", "--", s.Revision}
	out, err := sourceGit(append(args, s.archivePaths()...)...)
	if err != nil {
		return nil, nil, err
	}
	found := strings.Split(string(out), "\x00")
	for _, name := range s.archivePaths() {
		if slices.Contains(found, name) {
			present = append(present, name)
		} else {
			missing = append(missing, name)
		}
	}
	return present, missing, nil
}

func sourceTreeIndex(s source, root string) (sourceTree, error) {
	if !s.Collection {
		files, err := sourceFiles(root)
		return sourceTree{s.ID: files}, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	tree := sourceTree{}
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			continue
		}
		if !entry.IsDir() || !idValid(entry.Name()) {
			return nil, errors.New("invalid source collection entry")
		}
		if tree[entry.Name()], err = sourceFiles(filepath.Join(root, entry.Name())); err != nil {
			return nil, err
		}
	}
	return tree, nil
}

func sourceFiles(root string) (map[string]string, error) {
	files := map[string]string{}
	err := treeWalk(root, func(name string, info os.FileInfo) error {
		if info.IsDir() {
			return nil
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, name)
		files[filepath.ToSlash(rel)] = fmt.Sprintf("%t:%s", info.Mode()&0100 != 0, hashBytes(data))
		return err
	})
	return files, err
}

func sourceTreeDiff(s source, name string, before, after sourceTree) ([]SourceSkillChange, error) {
	changes := []SourceSkillChange{}
	all := maps.Clone(before)
	maps.Copy(all, after)
	for _, original := range slices.Sorted(maps.Keys(all)) {
		id, err := s.importID(name, original)
		if err != nil {
			return nil, err
		}
		old, existed := before[original]
		current, remains := after[original]
		change := SourceSkillChange{ID: original, RuntimeID: id, Action: "modified", Files: []string{}}
		for _, item := range inventoryDiff(old, current).Details {
			change.Files = append(change.Files, item.Action+" "+item.ID)
		}
		switch {
		case !existed:
			change.Action = "added"
		case !remains:
			change.Action = "removed"
		case len(change.Files) == 0:
			continue
		}
		changes = append(changes, change)
	}
	return changes, nil
}

// 미배포 편집본과의 충돌은 apply --dry-run에서 확인한다.
func sourceCollisions(c config, s source, after sourceTree, report *SourceDiffReport) error {
	active, err := activeRuntimeRead(c)
	if err != nil {
		return nil
	}
	report.CollisionsChecked = true
	for _, original := range slices.Sorted(maps.Keys(after)) {
		id, err := s.importID(report.Name, original)
		if err != nil {
			return err
		}
		n, used := active.nodes[id]
		if used && (n.Provenance == nil || n.Provenance.Source != report.Name) {
			report.Collisions = append(report.Collisions, id)
		}
	}
	return nil
}
