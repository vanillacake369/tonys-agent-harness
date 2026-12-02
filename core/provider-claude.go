package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type ClaudeSettingsResult struct {
	Path, Backup string
	Changed      bool
}

func ClaudeTerminalSettings(harness string) map[string]any {
	return map[string]any{
		"editorMode":          "vim",
		"vimInsertModeRemaps": map[string]any{"jj": "<Esc>"},
		"spinnerTipsEnabled":  false,
		"statusLine": map[string]any{
			"type":                 "command",
			"command":              claudeShellPath(harness) + " provider claude-statusline",
			"hideVimModeIndicator": true,
		},
	}
}

func claudeShellPath(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
}

/*
명시적 설정 적용만 Claude 사용자 파일을 갱신한다. 고정된 잠금 파일로 Harness 실행을
직렬화하고, 검증이나 백업에 실패하면 기존 설정을 유지한다.
*/
func ConfigureClaude(harness string) (result ClaudeSettingsResult, resultErr error) {
	root, err := claudeSettingsRoot()
	if err != nil {
		return result, err
	}
	result.Path = filepath.Join(root, "settings.json")
	lock, err := openOperationLock(filepath.Join(root, ".harness-settings.lock"))
	if err != nil {
		return result, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	before, err := optionalClaudeSettings(result.Path)
	if err != nil {
		return result, err
	}
	after, err := mergeClaudeSettings(before, root, harness)
	if err != nil {
		return result, err
	}
	if bytes.Equal(before, after) {
		result.Changed, err = archiveLegacyClaudeRenderer(root)
		return result, err
	}
	if before != nil {
		result.Backup, err = backupClaudeSettings(root, before)
		if err != nil {
			return result, err
		}
	}
	if err = writeClaudeFile(result.Path, before, after); err != nil {
		return result, err
	}
	result.Changed = true
	_, err = archiveLegacyClaudeRenderer(root)
	return result, err
}

func writeClaudeFile(path string, before, after []byte) error {
	return atomicWriteChecked(path, after, func() error {
		current, readErr := optionalClaudeSettings(path)
		if readErr != nil {
			return readErr
		}
		if !bytes.Equal(current, before) || (current == nil) != (before == nil) {
			return errors.New("Claude settings changed during update; retry after saving your edits")
		}
		return nil
	})
}

func claudeSettingsRoot() (string, error) {
	root := os.Getenv("CLAUDE_CONFIG_DIR")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".claude")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("Claude configuration directory is an unmanaged link or file")
	}
	return filepath.EvalSymlinks(root)
}

func optionalClaudeSettings(path string) ([]byte, error) {
	data, err := readRegular(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return data, err
}

/*
권한, 환경 변수, 훅과 사용자가 추가한 객체 항목을 유지한다.
파싱할 수 없는 파일 또는 설정 객체는 덮어쓰지 않는다.
*/
func mergeClaudeSettings(before []byte, root, harness string) ([]byte, error) {
	settings := make(map[string]json.RawMessage)
	if before != nil {
		if err := json.Unmarshal(before, &settings); err != nil || settings == nil {
			return nil, errors.New("Claude settings must be a valid JSON object")
		}
	}
	if err := cleanClaudeLegacySettings(settings, root); err != nil {
		return nil, err
	}
	for key, value := range ClaudeTerminalSettings(harness) {
		merged, err := mergeClaudeSetting(settings[key], value)
		if err != nil {
			return nil, err
		}
		settings[key] = merged
	}
	after, err := json.MarshalIndent(settings, "", "  ")
	return append(after, '\n'), err
}

func mergeClaudeSetting(before json.RawMessage, value any) (json.RawMessage, error) {
	fields, ok := value.(map[string]any)
	if !ok {
		return json.Marshal(value)
	}
	var existing map[string]json.RawMessage
	if len(before) != 0 {
		if err := json.Unmarshal(before, &existing); err != nil {
			return nil, errors.New("Claude terminal settings must use JSON objects for statusLine and Vim remaps")
		}
	}
	if existing == nil {
		existing = make(map[string]json.RawMessage)
	}
	for key, field := range fields {
		encoded, err := json.Marshal(field)
		if err != nil {
			return nil, err
		}
		existing[key] = encoded
	}
	return json.Marshal(existing)
}

func backupClaudeSettings(root string, data []byte) (string, error) {
	backup, err := os.CreateTemp(root, ".settings.json.harness-backup-")
	if err != nil {
		return "", err
	}
	name := backup.Name()
	_, err = backup.Write(data)
	if err == nil {
		err = backup.Sync()
	}
	if err = errors.Join(err, backup.Close()); err != nil {
		cleanupPath(&err, name)
		return "", err
	}
	return name, nil
}
