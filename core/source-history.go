package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"
)

const (
	sourcePending     = "PENDING"
	sourceCommitted   = "COMMITTED"
	sourceNotReplaced = "NOT_REPLACED"
	sourceUnknown     = "UNKNOWN"
)

var sourceRecordIDPattern = regexp.MustCompile(`^p[0-9]{6}$`)

var errSourceHistoryIncomplete = errors.New("source pin replaced; history is not finalized; " +
	"the next source pin finalizes it")

/*
pin 한 번의 등록 정보 전후를 나타낸다. Previous와 Candidate는 등록 파일 전체의 지문이다.
등록 파일과 같은 정보이므로 평문이지만 스킬 본문과 인증 정보는 담지 않는다.
*/
type sourceRecord struct {
	SchemaVersion int    `json:"schema_version"`
	ID            string `json:"id"`
	Time          string `json:"time"`
	Parent        string `json:"parent,omitempty"`
	Name          string `json:"name"`
	Result        string `json:"result"`
	Previous      string `json:"previous"`
	Candidate     string `json:"candidate"`
	Before        source `json:"before"`
	After         source `json:"after"`
}

func (r sourceRecord) valid(id string) bool {
	return r.SchemaVersion == 1 && r.ID == id && sourceRecordIDPattern.MatchString(id) && r.Name != "" &&
		r.Result != "" && sourceCacheNamePattern.MatchString(r.Previous) &&
		sourceCacheNamePattern.MatchString(r.Candidate)
}

type sourceHistory struct {
	dir     string
	records []sourceRecord
}

// 조회는 디렉터리를 만들지 않는다. 체크아웃 경로가 다르면 서로 독립된 이력이다.
func sourceHistoryRead(c config) (sourceHistory, error) {
	dir, err := dataHistoryDir(c, "source-history", c.repo)
	if err != nil {
		return sourceHistory{}, err
	}
	history := sourceHistory{dir: dir}
	if err = vaultDataCheck(c.data); err != nil {
		return history, err
	}
	for _, path := range []string{filepath.Dir(dir), dir} {
		if err = existingPrivateDir(path); err != nil {
			return history, fmt.Errorf("source history: %w", err)
		}
	}
	history.records, err = recordsRead[sourceRecord](dir, fmt.Sprintf(
		"to continue, move %s elsewhere to keep it and retry; a new history starts from the current registry", dir))
	return history, err
}

/*
서로 다른 상태가 같은 체크아웃을 쓸 수 있으므로 작업 잠금 다음에 이력 잠금을 획득한다.
중단된 pin은 등록 파일의 지문으로 판정한다. 직접 편집되어 판정할 수 없으면 현재 파일을 새 기준으로 삼는다.
*/
func sourceHistoryOpen(c config) (*sourceHistory, *os.File, error) {
	history, err := sourceHistoryRead(c)
	if err != nil {
		return nil, nil, err
	}
	if err = os.MkdirAll(c.data, 0700); err != nil {
		return nil, nil, err
	}
	for _, path := range []string{filepath.Dir(history.dir), history.dir} {
		if err = privateDir(path); err != nil {
			return nil, nil, fmt.Errorf("source history: %w", err)
		}
	}
	lock, err := openOperationLock(filepath.Join(history.dir, "history.lock"))
	if err != nil {
		return nil, nil, err
	}
	// 잠금을 잡기 전에 다른 작업이 기록을 추가했을 수 있으므로 다시 읽는다.
	history, err = sourceHistoryRead(c)
	if err == nil {
		err = history.settle(c)
	}
	if err != nil {
		return nil, nil, errors.Join(err, lock.Close())
	}
	return &history, lock, nil
}

func (h *sourceHistory) settle(c config) error {
	if len(h.records) == 0 || h.records[len(h.records)-1].Result != sourcePending {
		return nil
	}
	registry, err := sourceRegistryRead(c.repo)
	if err != nil {
		return err
	}
	last := h.records[len(h.records)-1]
	switch hashBytes(registry.data) {
	case last.Candidate:
		return h.close(sourceCommitted)
	case last.Previous:
		return h.close(sourceNotReplaced)
	}
	return h.close(sourceUnknown)
}

func (h *sourceHistory) close(result string) error {
	last := &h.records[len(h.records)-1]
	last.Result = result
	return recordWrite(h.dir, last.ID, *last)
}

func (h *sourceHistory) add(record sourceRecord) error {
	if len(h.records) != 0 {
		record.Parent = h.records[len(h.records)-1].ID
	}
	id, err := recordNextID("p", record.Parent)
	if err != nil {
		return err
	}
	record.SchemaVersion, record.ID, record.Time = 1, id, time.Now().UTC().Format(time.RFC3339)
	if !record.valid(id) {
		return errors.New("invalid source history record")
	}
	h.records = append(h.records, record)
	return recordWrite(h.dir, id, record)
}

type sourceReplacement struct {
	name          string
	before, after source
	registry      sourceRegistry
	data          []byte
	check         func() error
}

/*
교체 예정 기록을 먼저 남기고 등록 파일을 원자적으로 교체한 뒤 확정한다.
이력을 쓰지 못하면 기존 pin을 유지한다. 같은 내용의 pin은 새 기록을 만들지 않는다.
*/
func (h *sourceHistory) replace(change sourceReplacement) error {
	write := func() error { return atomicWriteChecked(change.registry.path, change.data, change.check) }
	if reflect.DeepEqual(change.before, change.after) {
		return write()
	}
	err := h.add(sourceRecord{Name: change.name, Result: sourcePending, Before: change.before, After: change.after,
		Previous: hashBytes(change.registry.data), Candidate: hashBytes(change.data)})
	if err != nil {
		return fmt.Errorf("source pin unchanged; history could not be written: %s", PublicError(err))
	}
	err = write()
	if err != nil && !errors.Is(err, errAtomicWriteDurability) {
		return errors.Join(err, h.close(sourceNotReplaced))
	}
	if closeErr := h.close(sourceCommitted); closeErr != nil {
		return errors.Join(err, errSourceHistoryIncomplete, closeErr)
	}
	return err
}

// URL은 요청한 경우에만 채운다. 삭제한 비공개 저장소의 주소도 이력에 남아 있기 때문이다.
type SourceSelection struct {
	URL           string            `json:"url,omitempty"`
	Revision      string            `json:"rev"`
	Path          string            `json:"path"`
	ID            string            `json:"id"`
	Collection    bool              `json:"collection,omitempty"`
	Phases        map[string]string `json:"phases"`
	SelectByPhase bool              `json:"select_by_phase,omitempty"`
	ReviewedTree  string            `json:"reviewed_tree_sha256,omitempty"`
}

func (s source) selection(verbose bool) SourceSelection {
	view := SourceSelection(s)
	if !verbose {
		view.URL = ""
	}
	return view
}

type SourcePinVersion struct {
	ID     string          `json:"id"`
	Time   string          `json:"time"`
	Result string          `json:"result"`
	Before SourceSelection `json:"before"`
	After  SourceSelection `json:"after"`
}

type SourceDeployment struct {
	ID         string          `json:"id"`
	Time       string          `json:"time"`
	Generation string          `json:"generation"`
	Active     bool            `json:"active"`
	Selection  SourceSelection `json:"selection"`
}

type SourceHistoryReport struct {
	SchemaVersion int                `json:"schema_version"`
	Name          string             `json:"name"`
	Pins          []SourcePinVersion `json:"pins"`
	Deployments   []SourceDeployment `json:"deployments"`
	Warnings      []string           `json:"warnings"`
}

// 등록을 해제한 Source도 기록이 있으면 조회할 수 있다. 잠금과 상태 생성 없이 읽는다.
func ReadSourceHistory(name string, verbose bool) (SourceHistoryReport, error) {
	report := SourceHistoryReport{SchemaVersion: 1, Name: name, Pins: []SourcePinVersion{},
		Deployments: []SourceDeployment{}, Warnings: []string{}}
	c, err := loadConfig()
	if err != nil {
		return report, err
	}
	history, err := sourceHistoryRead(c)
	if err != nil {
		return report, err
	}
	for _, r := range history.records {
		if r.Name == name {
			report.Pins = append(report.Pins, SourcePinVersion{ID: r.ID, Time: r.Time, Result: r.Result,
				Before: r.Before.selection(verbose), After: r.After.selection(verbose)})
		}
	}
	if report.Deployments, err = sourceDeployments(c, name, verbose); err != nil {
		report.Warnings = append(report.Warnings, "deployment records are not shown: "+PublicError(err))
	}
	// 등록 파일이 손상됐을 때 되돌릴 정보를 찾는 명령이므로 기록이 있으면 등록 파일을 읽지 않는다.
	if len(report.Pins)+len(report.Deployments) != 0 {
		return report, nil
	}
	sources, err := sourcesRead(c)
	if err != nil {
		return report, err
	}
	if _, registered := sources[name]; !registered {
		// 읽지 못한 배포 기록에 있던 Source일 수 있으므로 그 사실도 함께 알린다.
		return report, errors.New(strings.Join(append([]string{"unknown source"}, report.Warnings...), "; "))
	}
	return report, nil
}

func sourceDeployments(c config, name string, verbose bool) ([]SourceDeployment, error) {
	rows := []SourceDeployment{}
	if err := stateBindingCheck(c); err != nil {
		return rows, err
	}
	records, err := deploymentRecordsRead(c)
	if err != nil {
		return rows, err
	}
	live, err := livePath(c)
	if err != nil {
		return rows, err
	}
	for i, r := range records {
		s, used := r.Sources[name]
		if !used {
			continue
		}
		active := i == len(records)-1 && live != "" && r.Generation == filepath.Base(live)
		rows = append(rows, SourceDeployment{ID: r.ID, Time: r.Time, Generation: r.Generation, Active: active,
			Selection: s.selection(verbose)})
	}
	return rows, nil
}
