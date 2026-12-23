package core

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"
)

var deploymentRecordIDPattern = regexp.MustCompile(`^d[0-9]{6}$`)

/*
활성 세대를 만든 입력을 기록한다. 세대 안에 두면 CLI 버전만 바뀌어도 재배포되므로 상태 디렉터리에 따로 둔다.
Content는 Source를 합치기 전 로컬 원본의 평문 트리 해시이고, Sources는 후보를 만들 때 실제로 읽은 선택 정보다.
*/
type deploymentRecord struct {
	SchemaVersion int               `json:"schema_version"`
	ID            string            `json:"id"`
	Time          string            `json:"time"`
	Version       string            `json:"cli_version"`
	Generation    string            `json:"generation"`
	Archive       string            `json:"archive_sha256"`
	Content       string            `json:"local_tree_sha256"`
	Sources       map[string]source `json:"sources"`
}

func (r deploymentRecord) valid(id string) bool {
	return r.SchemaVersion == 1 && r.ID == id && deploymentRecordIDPattern.MatchString(id) && r.Sources != nil &&
		strings.HasPrefix(r.Generation, "generation-") && sourceCacheNamePattern.MatchString(r.Archive) &&
		sourceCacheNamePattern.MatchString(r.Content)
}

// CLI 버전만 다르면 같은 배포로 본다.
func (r deploymentRecord) sameInput(other deploymentRecord) bool {
	return r.Generation == other.Generation && r.Archive == other.Archive && r.Content == other.Content &&
		reflect.DeepEqual(r.Sources, other.Sources)
}

func deploymentRecordDir(c config) string { return filepath.Join(c.state, "deployments") }

func deploymentRecordsRead(c config) ([]deploymentRecord, error) {
	dir := deploymentRecordDir(c)
	for _, path := range []string{c.state, dir} {
		if err := existingPrivateDir(path); err != nil {
			return nil, fmt.Errorf("deployment records: %w", err)
		}
	}
	return recordsRead[deploymentRecord](dir, fmt.Sprintf(
		"to continue, move %s elsewhere to keep it and run harness apply; "+
			"records restart from the active runtime", dir))
}

/*
활성화 이후의 별도 단계다. 작업 잠금 안에서만 호출하며 실패해도 활성 세대를 되돌리지 않는다.
이전 실행에서 기록하지 못했다면 재배포 없이 여기서 보완한다.
*/
func deploymentRecordSave(c config, record deploymentRecord) error {
	live, err := livePath(c)
	if err != nil {
		return err
	}
	if live == "" {
		return errors.New("active runtime is missing")
	}
	records, err := deploymentRecordsRead(c)
	if err != nil {
		return err
	}
	last := ""
	record.Generation = filepath.Base(live)
	if len(records) != 0 {
		last = records[len(records)-1].ID
	}
	if last != "" && records[len(records)-1].sameInput(record) {
		return nil
	}
	if record.ID, err = recordNextID("d", last); err != nil {
		return err
	}
	record.SchemaVersion, record.Time = 1, time.Now().UTC().Format(time.RFC3339)
	if !record.valid(record.ID) {
		return errors.New("invalid deployment record")
	}
	if err = privateDir(deploymentRecordDir(c)); err != nil {
		return err
	}
	return recordWrite(deploymentRecordDir(c), record.ID, record)
}
