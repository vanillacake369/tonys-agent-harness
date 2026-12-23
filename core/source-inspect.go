package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
)

const (
	sourceSame      = "SAME"
	sourceDifferent = "DIFFERENT"
	sourceUnpinned  = "UNPINNED"
	sourceNone      = "NONE"
)

// 활성 SHA와 배포 대기 여부는 확인한 경우에만 값을 가진다. 확인할 수 없으면 UNKNOWN이다.
type SourceDetail struct {
	SourceStatus
	Active  string `json:"active_revision"`
	Pending string `json:"deployment_pending"`
}

type SourceDetailReport struct {
	SchemaVersion int            `json:"schema_version"`
	Sources       []SourceDetail `json:"sources"`
	Warnings      []string       `json:"warnings"`
}

type activeRuntime struct {
	generation string
	nodes      map[string]node
}

func activeRuntimeRead(c config) (activeRuntime, error) {
	var active activeRuntime
	for _, path := range []string{c.state, c.runtime} {
		if err := existingPrivateDir(path); err != nil {
			return active, err
		}
	}
	if err := stateBindingCheck(c); err != nil {
		return active, err
	}
	live, err := livePath(c)
	if err != nil {
		return active, err
	}
	if live == "" {
		return active, errors.New("no active runtime")
	}
	data, err := readRegular(filepath.Join(live, runtimeGraphFile))
	if err != nil {
		return active, err
	}
	var graph struct {
		Capabilities map[string]node `json:"capabilities"`
	}
	if err = json.Unmarshal(data, &graph); err != nil {
		return active, errors.New("invalid runtime graph")
	}
	return activeRuntime{generation: filepath.Base(live), nodes: graph.Capabilities}, nil
}

// 출처가 없거나 한 Source에 여러 SHA가 보이면 어느 커밋이 배포됐는지 단정하지 않는다.
func (a activeRuntime) revision(name string) string {
	found := sourceUnknown
	for _, n := range a.nodes {
		if n.Provenance == nil || n.Provenance.Source != name {
			continue
		}
		if found != sourceUnknown && found != n.Provenance.Revision {
			return sourceUnknown
		}
		found = n.Provenance.Revision
	}
	return found
}

/*
네트워크, age 키, 잠금, 상태 생성 없이 pin과 활성 배포를 비교한다.
배포 기록이 활성 세대와 일치할 때만 대기 여부를 판정하고, 등록을 해제했지만 배포된 Source도 표시한다.
*/
func ReadSourceDetails() (SourceDetailReport, error) {
	report := SourceDetailReport{SchemaVersion: 1, Sources: []SourceDetail{}, Warnings: []string{}}
	c, err := loadConfig()
	if err != nil {
		return report, err
	}
	sources, err := sourcesRead(c)
	if err != nil {
		return report, err
	}
	active, err := activeRuntimeRead(c)
	if err != nil {
		report.Warnings = append(report.Warnings, "active runtime: "+PublicError(err))
	}
	deployed, err := deployedSources(c, active)
	if err != nil {
		report.Warnings = append(report.Warnings, PublicError(err))
	}
	names := maps.Clone(sources)
	maps.Copy(names, deployed)
	for _, name := range slices.Sorted(maps.Keys(names)) {
		s := sources[name]
		row := SourceDetail{SourceStatus: SourceStatus{Name: name, Pinned: s.valid(), Revision: s.Revision},
			Active: active.revision(name), Pending: sourceUnknown}
		if deployed != nil {
			row.compare(s, deployed)
		}
		report.Sources = append(report.Sources, row)
	}
	return report, nil
}

func (row *SourceDetail) compare(s source, deployed map[string]source) {
	used, ok := deployed[row.Name]
	if !ok && row.Active == sourceUnknown {
		row.Active = sourceNone
	}
	pending := ok != row.Pinned || ok && !reflect.DeepEqual(used, s)
	row.Pending = fmt.Sprintf("%t", pending)
}

func deployedSources(c config, active activeRuntime) (map[string]source, error) {
	if active.generation == "" {
		return nil, nil
	}
	records, err := deploymentRecordsRead(c)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 || records[len(records)-1].Generation != active.generation {
		return nil, errors.New("no deployment record for the active runtime; run harness apply to add it")
	}
	return records[len(records)-1].Sources, nil
}

type SourceCheck struct {
	Name      string `json:"name"`
	Revision  string `json:"revision"`
	Remote    string `json:"remote_revision"`
	CheckedAt string `json:"checked_at"`
	State     string `json:"state"`
	Error     string `json:"error,omitempty"`
}

type SourceCheckReport struct {
	SchemaVersion int           `json:"schema_version"`
	Sources       []SourceCheck `json:"sources"`
}

/*
이름이 비어 있으면 모든 Source의 원격 HEAD를 조회한다. 등록 파일은 바꾸지 않는다.
일부가 실패해도 나머지 결과를 돌려주며, 실패가 하나라도 있으면 오류를 함께 반환한다.
*/
func CheckSources(name string) (SourceCheckReport, error) {
	report := SourceCheckReport{SchemaVersion: 1, Sources: []SourceCheck{}}
	c, err := loadConfig()
	if err != nil {
		return report, err
	}
	sources, err := sourcesRead(c)
	if err != nil {
		return report, err
	}
	names := slices.Sorted(maps.Keys(sources))
	if name != "" {
		if _, ok := sources[name]; !ok {
			return report, errors.New("unknown source")
		}
		names = []string{name}
	}
	failed := 0
	for _, id := range names {
		row := sourceCheck(id, sources[id])
		if row.Error != "" {
			failed++
		}
		report.Sources = append(report.Sources, row)
	}
	if failed != 0 {
		return report, fmt.Errorf("%d of %d source checks failed", failed, len(names))
	}
	return report, nil
}

func sourceCheck(name string, s source) SourceCheck {
	row := SourceCheck{Name: name, Revision: s.Revision, CheckedAt: time.Now().UTC().Format(time.RFC3339),
		State: sourceUnknown}
	head, err := sourceRemoteHead(s)
	if err != nil {
		row.Error = fmt.Sprintf("source %s remote check failed: %s; verify Git credentials and repository access",
			name, PublicError(err))
		return row
	}
	row.Remote = head
	switch {
	case s.Revision == "":
		row.State = sourceUnpinned
	case s.Revision == head:
		row.State = sourceSame
	default:
		row.State = sourceDifferent
	}
	return row
}

// 원격 HEAD는 검토 후보일 뿐이다. SHA가 다르다는 사실만으로 더 최신이라고 판정하지 않는다.
func sourceRemoteHead(s source) (string, error) {
	out, err := sourceGit("ls-remote", "--exit-code", s.URL, "HEAD")
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(out))
	if len(fields) != 2 || !revisionPattern.MatchString(fields[0]) {
		return "", errors.New("invalid remote HEAD")
	}
	return fields[0], nil
}
