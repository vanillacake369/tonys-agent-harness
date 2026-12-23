package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// 이력은 종류마다 소유 단위와 잠금이 다르다. 여기서는 기록 파일을 읽고 쓰는 방법만 공유한다.
type historyRecord interface{ valid(id string) bool }

/*
이력은 체크아웃과 상태 디렉터리 밖에 두어 Git, Nix, 상태 정리의 대상이 되지 않게 한다.
루트를 정하지 않은 호출은 실제 사용자 디렉터리로 대체하지 않고 거부한다.
*/
func dataHistoryDir(c config, kind, owner string) (string, error) {
	if c.data == "" {
		return "", errors.New("history directory is not configured")
	}
	if inside(c.repo, c.data) || inside(c.state, c.data) || inside("/nix/store", c.data) {
		return "", errors.New("history directory must be outside the checkout, state directory and Nix store")
	}
	return filepath.Join(c.data, kind, hashBytes([]byte(owner))[:16]), nil
}

// 읽을 수 없는 기록을 건너뛰면 현재 버전을 잘못 판정하므로 중단하고 빠져나올 방법을 알린다.
func recordsRead[T historyRecord](dir, recovery string) ([]T, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records []T
	for _, entry := range entries {
		// 원자적 교체가 중단되면 이름이 다른 임시 파일이 남을 수 있다.
		id, isRecord := strings.CutSuffix(entry.Name(), ".json")
		if !isRecord {
			continue
		}
		record, err := recordRead[T](filepath.Join(dir, entry.Name()), id)
		if err != nil {
			return nil, fmt.Errorf("%s; %s", PublicError(err), recovery)
		}
		records = append(records, record)
	}
	return records, nil
}

func recordRead[T historyRecord](path, id string) (T, error) {
	var record T
	data, err := readRegular(path)
	if err != nil {
		return record, err
	}
	if err = json.Unmarshal(data, &record); err != nil || !record.valid(id) {
		return record, fmt.Errorf("invalid or unsupported history record %s", id)
	}
	return record, nil
}

func recordWrite(dir, id string, record any) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dir, id+".json"), append(data, '\n'))
}

// 이름 순서가 기록 순서와 같도록 자릿수를 고정한다.
func recordNextID(prefix, last string) (string, error) {
	number := 0
	if last != "" {
		var err error
		if number, err = strconv.Atoi(strings.TrimPrefix(last, prefix)); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%s%06d", prefix, number+1), nil
}
