package core

import (
	"bytes"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const referenceScope = "static relative paths in imported skill files; dynamically built paths are not checked"

// 중간의 ../부터 읽으면 앞부분에 따라 달라지는 대상을 잘못 해석하므로 경로 전체를 하나로 읽는다.
var (
	urlPattern            = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://\S+`)
	pathTokenPattern      = regexp.MustCompile(`[$A-Za-z0-9._/-]*\.\./[A-Za-z0-9._/-]+`)
	variablePrefixPattern = regexp.MustCompile(`^(?:\$[A-Za-z0-9_]+)?/(?:\./)*`)
)

// BrokenReference는 원본에서는 형제 스킬을 가리키지만 배포된 위치에서는 대상이 없는 참조다.
type BrokenReference struct {
	Skill  string `json:"skill"`
	File   string `json:"file"`
	Target string `json:"target"`
}

type ReferenceCheck struct {
	Scope  string            `json:"scope"`
	Skills int               `json:"skills"`
	Broken []BrokenReference `json:"broken"`
}

/*
외부 스킬은 가져올 때 디렉터리 이름이 바뀌거나 일부만 선택되므로 형제 스킬을 가리키는 상대경로가 끊길 수 있다.
배포될 배치에서 대상이 있는지만 확인한다. 원본을 고치거나 스킬을 추가하거나 스크립트를 실행하지 않는다.
*/
func referenceScan(bundle string, nodes map[string]node) (*ReferenceCheck, error) {
	check := &ReferenceCheck{Scope: referenceScope, Broken: []BrokenReference{}}
	for id, n := range nodes {
		if n.Provenance == nil {
			continue
		}
		check.Skills++
		broken, err := skillReferences(bundle, id, *n.Provenance)
		if err != nil {
			return nil, err
		}
		check.Broken = append(check.Broken, broken...)
	}
	if check.Skills == 0 {
		return nil, nil
	}
	slices.SortFunc(check.Broken, func(a, b BrokenReference) int {
		return strings.Compare(a.Skill+"\n"+a.File+"\n"+a.Target, b.Skill+"\n"+b.File+"\n"+b.Target)
	})
	return check, nil
}

func skillReferences(bundle, id string, origin provenance) ([]BrokenReference, error) {
	var broken []BrokenReference
	root := filepath.Join(bundle, id)
	err := treeWalk(root, func(name string, info fs.FileInfo) error {
		if info.IsDir() {
			return nil
		}
		data, err := os.ReadFile(name)
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			return err
		}
		file, err := filepath.Rel(root, name)
		for _, target := range brokenTargets(bundle, filepath.Join(id, file), origin, data) {
			broken = append(broken, BrokenReference{Skill: id, File: filepath.ToSlash(file), Target: target})
		}
		return err
	})
	return broken, err
}

// 참조는 그 문자열이 있는 파일의 디렉터리를 기준으로 해석한다.
func brokenTargets(bundle, file string, origin provenance, data []byte) []string {
	var targets []string
	directory := path.Dir(filepath.ToSlash(file))
	id, inner, _ := strings.Cut(directory, "/")
	for _, token := range pathTokenPattern.FindAllString(urlPattern.ReplaceAllString(string(data), " "), -1) {
		reference := referencePath(token)
		deployed := path.Join(directory, reference)
		if reference == "" || deployed == id || strings.HasPrefix(deployed, id+"/") {
			continue
		}
		isSibling := siblingPath(origin.Path, path.Join(origin.Path, inner, reference))
		if !isSibling || slices.Contains(targets, reference) || exists(filepath.Join(bundle, deployed)) {
			continue
		}
		targets = append(targets, reference)
	}
	return targets
}

/*
"$(dirname "$0")/../x"나 "$DIR/../x"처럼 앞에 붙은 표현식은 파일의 디렉터리로 본다.
중간이 생략된 경로와 절대경로는 상대경로로 해석할 수 없으므로 빈 문자열을 반환한다.
*/
func referencePath(token string) string {
	token = strings.TrimRight(token, "./")
	if strings.Contains(token, "...") {
		return ""
	}
	if prefix := variablePrefixPattern.FindString(token); prefix != "" {
		token = token[len(prefix):]
		if prefix[0] == '/' && !strings.HasPrefix(token, "../") {
			return ""
		}
	}
	return token
}

// 저장소의 다른 위치와 최상위에 있는 단일 스킬의 이웃은 스킬인지 알 수 없으므로 제외한다.
func siblingPath(skill, resolved string) bool {
	inner, within := strings.CutPrefix(resolved, path.Dir(skill)+"/")
	name, _, _ := strings.Cut(inner, "/")
	return within && idValid(name)
}
