package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

/*
Claude의 경고를 발생시키는 여섯 규칙만 제거한다. 경로가 지정된 규칙과
deny·ask 설정은 원본 그대로 유지한다.
*/
func cleanClaudeLegacySettings(settings map[string]json.RawMessage, root string) error {
	if err := cleanClaudeAllowRules(settings); err != nil {
		return err
	}
	var legacy struct {
		Type    string
		Command string
	}
	if json.Unmarshal(settings["subagentStatusLine"], &legacy) != nil || legacy.Type != "command" {
		return nil
	}
	target := filepath.Join(root, "hooks", "subagent-statusline.sh")
	if legacy.Command == "~/.claude/hooks/subagent-statusline.sh" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		target = filepath.Join(home, ".claude", "hooks", "subagent-statusline.sh")
	} else if legacy.Command != target && legacy.Command != claudeShellPath(target) {
		return nil
	}
	_, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		delete(settings, "subagentStatusLine")
		return nil
	}
	return err
}

func cleanClaudeAllowRules(settings map[string]json.RawMessage) error {
	if len(settings["permissions"]) == 0 {
		return nil
	}
	var permissions map[string]json.RawMessage
	if json.Unmarshal(settings["permissions"], &permissions) != nil {
		return errors.New("Claude permissions must be a JSON object")
	}
	if len(permissions["allow"]) == 0 {
		return nil
	}
	var original []json.RawMessage
	if json.Unmarshal(permissions["allow"], &original) != nil {
		return errors.New("Claude permissions.allow must be an array")
	}
	kept := make([]json.RawMessage, 0, len(original))
	for _, entry := range original {
		var rule string
		_ = json.Unmarshal(entry, &rule)
		switch rule {
		case "Read(*)", "Glob(*)", "Grep(*)", "Edit(*)", "Write(*)", "NotebookEdit(*)":
		default:
			kept = append(kept, entry)
		}
	}
	if len(kept) == len(original) {
		return nil
	}
	allow, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	permissions["allow"] = allow
	settings["permissions"], err = json.Marshal(permissions)
	return err
}

/*
이전 Harness가 설치한 스크립트의 전체 내용이 일치할 때만 함께 보관한다.
먼저 새 설정을 반영해 실행 중인 Claude가 존재하지 않는 파일을 참조하지 않게 한다.
*/
func archiveLegacyClaudeRenderer(root string) (bool, error) {
	const previousRenderer = "d1291d463d5fb2f39ddcee801f68d4c679a2b074ec969a6952ffa8d157808f13"
	path := filepath.Join(root, "statusline.py")
	data, err := readRegular(path)
	if err != nil || hashBytes(data) != previousRenderer {
		return false, nil
	}
	archive := filepath.Join(root, ".statusline.py.harness-legacy")
	if _, err = os.Lstat(archive); err == nil {
		return false, errors.New("Claude legacy status line archive already exists")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err = os.Rename(path, archive); err != nil {
		return false, err
	}
	return true, nil
}
