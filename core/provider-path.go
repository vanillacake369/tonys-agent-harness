package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// 카탈로그 경로가 바뀌어도 승인 당시 만든 링크를 찾을 수 있도록 별도 파일에 경로를 남긴다.
func providerPathFile(c config, name string) string { return providerMarker(c, name) + ".path" }

func providerRecordedPath(c config, name string) (string, error) {
	data, err := readRegular(providerPathFile(c, name))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("%s in the state directory cannot be read: %s",
			filepath.Base(providerPathFile(c, name)), PublicError(err))
	}
	path, terminated := strings.CutSuffix(string(data), "\n")
	if !terminated || !providerPathValid(path) {
		return "", fmt.Errorf("invalid recorded skills path in %s; inspect the file in the state directory",
			filepath.Base(providerPathFile(c, name)))
	}
	return path, nil
}

// from이 비어 있으면 기록이 없거나 카탈로그 경로와 같다.
type providerMove struct {
	from, link               string
	recorded, legacy, linked bool
}

func (m providerMove) moved() bool { return m.from != "" }

/*
승인 당시 경로와 현재 카탈로그 경로를 비교한다.
기록이 없는 구형 승인은 이전 경로를 입증할 수 없으므로 현재 경로로 간주한다.
링크를 확인할 수 없으면 해제된 것으로 보지 않고 오류를 반환한다.
*/
func providerMoveRead(c config, definition providerDefinition) (providerMove, error) {
	from, err := providerRecordedPath(c, definition.Name)
	if err != nil || from == "" || from == definition.SkillsPath {
		return providerMove{recorded: err == nil && from != ""}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return providerMove{}, err
	}
	move := providerMove{from: from, link: filepath.Join(home, from), recorded: true}
	if move.legacy = providerLegacy(c, move.link); move.legacy {
		move.linked = true
		return move, nil
	}
	// 옛 경로가 새 경로를 가리키는 링크로 바뀌었으면 관리 링크는 새 경로에서 한 번만 다룬다.
	if providerAlias(move.link, filepath.Join(home, definition.SkillsPath)) {
		return move, nil
	}
	if move.linked, err = providerLinked(c, move.link); err != nil {
		return move, fmt.Errorf("recorded skills path %s of provider %s cannot be inspected: %s",
			from, definition.Name, PublicError(err))
	}
	return move, nil
}

/*
경로에 이 상태의 관리 링크가 남아 있는지 읽기만 한다.
사용자가 경로를 심볼릭 링크로 바꿨어도 그 안에 관리 링크가 없으면 이미 해제된 것으로 본다.
제거할 때는 providerDetach가 안전한 실제 디렉터리인지 다시 검사한다.
*/
func providerLinked(c config, link string) (bool, error) {
	owned, err := providerStale(c, link, nil)
	if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
		return false, nil
	}
	return len(owned) != 0, err
}

func providerAlias(link, target string) bool {
	if providerSafeDir(link) == nil {
		return false
	}
	from, fromErr := os.Stat(link)
	to, toErr := os.Stat(target)
	return fromErr == nil && toErr == nil && os.SameFile(from, to)
}

// 이전 경로에 남은 관리 링크만 해제한다. 실패하면 호출자는 승인과 경로 기록을 유지해야 한다.
func (m providerMove) release(c config) error {
	if !m.linked {
		return nil
	}
	if err := providerDetach(c, m.link, true); err != nil {
		return fmt.Errorf("previous skills path %s was not released: %s; approval and path record kept",
			m.from, PublicError(err))
	}
	return nil
}

func (m providerMove) reason(definition providerDefinition) string {
	return fmt.Sprintf("skills path changed from %s to %s; run harness provider connect %s or "+
		"harness provider disconnect %s", m.from, definition.SkillsPath, definition.Name, definition.Name)
}

/*
이전 경로의 관리 링크를 먼저 해제하고 새 경로, 승인 순서로 기록한다.
해제에 실패하면 이전 기록을 유지해 다음 시도에서 같은 링크를 다시 찾는다.
승인 파일의 내용은 이전 바이너리와의 호환을 위해 바꾸지 않는다.
*/
func providerApprove(c config, definition providerDefinition) error {
	move, err := providerMoveRead(c, definition)
	if err != nil {
		return err
	}
	if err = move.release(c); err != nil {
		return err
	}
	if err = providerPathWrite(c, definition.Name, definition.SkillsPath); err != nil {
		return err
	}
	return atomicWrite(providerMarker(c, definition.Name), []byte("approved\n"))
}

func providerPathWrite(c config, name, path string) error {
	return atomicWrite(providerPathFile(c, name), []byte(path+"\n"))
}

// 구형 승인은 링크를 만들기 전에 경로를 한 번만 기록한다. 이미 있는 기록은 덮어쓰지 않는다.
func providerPathAdopt(c config, target providerTarget) error {
	recorded, err := providerRecordedPath(c, target.name)
	if err != nil || recorded != "" {
		return err
	}
	return providerPathWrite(c, target.name, target.relative)
}
