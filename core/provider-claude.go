package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

type ClaudeSettingsResult struct {
	Path, Backup string
	Keys         []string
	Changed      bool
}

func ClaudeTerminalSettings(catalog []byte, harness string) (map[string]json.RawMessage, error) {
	settings, err := parseClaudeDeclaration(catalog)
	if err != nil {
		return nil, err
	}
	settings["statusLine"], err = json.Marshal(map[string]any{
		"type":                 "command",
		"command":              "'" + strings.ReplaceAll(harness, "'", "'\"'\"'") + "' provider claude-statusline",
		"hideVimModeIndicator": true,
	})
	return settings, err
}

func readClaudeDeclaration() (map[string]json.RawMessage, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	repo, err := repositoryRoot(cwd)
	if err != nil {
		return nil, err
	}
	marker, err := os.Lstat(filepath.Join(repo, "core", "environment-public.txt"))
	if err != nil || !marker.Mode().IsRegular() {
		return nil, errors.New("run from a Harness checkout")
	}
	data, err := readRegular(filepath.Join(repo, "provider", "provider-catalog.json"))
	if err != nil {
		return nil, err
	}
	return parseClaudeDeclaration(data)
}

func parseClaudeDeclaration(data []byte) (map[string]json.RawMessage, error) {
	var catalog map[string]json.RawMessage
	var providers []map[string]json.RawMessage
	if json.Unmarshal(data, &catalog) != nil || json.Unmarshal(catalog["providers"], &providers) != nil {
		return nil, errors.New("invalid provider catalog")
	}
	var settings map[string]json.RawMessage
	for _, provider := range providers {
		var name string
		if json.Unmarshal(provider["name"], &name) != nil || name == "" {
			return nil, errors.New("invalid provider name in catalog")
		}
		if name != "claude" {
			continue
		}
		if settings != nil || json.Unmarshal(provider["settings"], &settings) != nil || settings == nil {
			return nil, errors.New("invalid Claude settings declaration")
		}
	}
	if settings == nil {
		return nil, errors.New("missing Claude settings declaration")
	}
	return settings, validateClaudeDeclaration(settings)
}

func validateClaudeDeclaration(settings map[string]json.RawMessage) error {
	for key, raw := range settings {
		var value any
		if json.Unmarshal(raw, &value) != nil || !validClaudePreference(key, value) {
			return errors.New("unsupported Claude settings declaration")
		}
	}
	return nil
}

func validClaudePreference(key string, value any) bool {
	switch key {
	case "editorMode":
		return value == "vim" || value == "normal"
	case "spinnerTipsEnabled":
		_, ok := value.(bool)
		return ok
	case "vimInsertModeRemaps":
		remaps, ok := value.(map[string]any)
		if !ok {
			return false
		}
		for pair, replacement := range remaps {
			if len(pair) != 2 || pair[0] < ' ' || pair[0] > '~' ||
				pair[1] < ' ' || pair[1] > '~' || replacement != "<Esc>" {
				return false
			}
		}
		return true
	}
	return false
}

/*
미리보기는 현재 파일과 공개 선언만 읽는다. 실제 적용은 잠금 아래 스냅샷을
다시 계산하고, 값이 바뀔 때만 백업과 원자 교체를 수행한다.
*/
func ConfigureClaude(preview bool) (result ClaudeSettingsResult, resultErr error) {
	desired, err := readClaudeDeclaration()
	if err != nil {
		return result, err
	}
	root, err := claudeSettingsRoot()
	if err != nil {
		return result, err
	}
	result.Path = filepath.Join(root, "settings.json")
	var lockedRoot os.FileInfo
	if !preview {
		if err = os.MkdirAll(root, 0700); err != nil {
			return result, err
		}
		root, err = claudeSettingsRoot()
		if err != nil {
			return result, err
		}
		result.Path = filepath.Join(root, "settings.json")
		lockedRoot, err = os.Lstat(root)
		if err != nil || !lockedRoot.IsDir() {
			return result, errClaudeRootChanged
		}
		lock, lockErr := openOperationLock(filepath.Join(root, ".harness-settings.lock"))
		if lockErr != nil {
			return result, lockErr
		}
		defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
		if !sameClaudeRoot(root, lockedRoot) {
			return result, errClaudeRootChanged
		}
	}
	before, err := optionalClaudeSettings(result.Path)
	if err != nil {
		return result, err
	}
	after, keys, err := planClaudeSettings(before, desired)
	result.Keys = keys
	if err != nil || len(keys) == 0 {
		return result, err
	}
	if preview {
		result.Changed = true
		return result, nil
	}
	if !sameClaudeRoot(root, lockedRoot) {
		return result, errClaudeRootChanged
	}
	if before != nil {
		result.Backup, err = backupClaudeSettings(root, before)
		if err != nil {
			return result, err
		}
	}
	if err = writeClaudeFile(result.Path, before, after, lockedRoot); err != nil {
		if result.Backup != "" && !sameClaudeRoot(root, lockedRoot) {
			result.Backup = ""
			err = errors.Join(err, errors.New("check the original Claude configuration directory for its backup"))
		}
		return result, err
	}
	result.Changed = true
	return result, nil
}

var errClaudeRootChanged = errors.New("Claude configuration directory changed during update")

func sameClaudeRoot(path string, expected os.FileInfo) bool {
	current, err := os.Lstat(path)
	return err == nil && current.IsDir() && os.SameFile(current, expected)
}

func writeClaudeFile(path string, before, after []byte, lockedRoot os.FileInfo) error {
	root := filepath.Dir(path)
	return atomicWriteChecked(path, after, func() error {
		if !sameClaudeRoot(root, lockedRoot) {
			return errClaudeRootChanged
		}
		current, readErr := optionalClaudeSettings(path)
		if readErr != nil {
			return readErr
		}
		if !bytes.Equal(current, before) || (current == nil) != (before == nil) {
			return errors.New("Claude settings changed during update; retry after saving your edits")
		}
		if !sameClaudeRoot(root, lockedRoot) {
			return errClaudeRootChanged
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
	if err = checkClaudeRoot(root); errors.Is(err, os.ErrNotExist) {
		return root, nil
	}
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(root)
}

func checkClaudeRoot(root string) error {
	info, err := os.Lstat(root)
	if err == nil && !info.IsDir() {
		return errors.New("Claude configuration directory is an unmanaged link or file")
	}
	return err
}

func optionalClaudeSettings(path string) ([]byte, error) {
	data, err := readRegular(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return data, err
}

/*
관리 대상 값만 계산한다. 선언과 값이 일치하면 원본을 반환해
들여쓰기나 키 순서 차이로 인한 재작성을 피한다.
*/
func planClaudeSettings(before []byte, desired map[string]json.RawMessage) ([]byte, []string, error) {
	settings := make(map[string]json.RawMessage)
	if before != nil && (json.Unmarshal(before, &settings) != nil || settings == nil) {
		return nil, nil, errors.New("Claude settings must be a valid JSON object")
	}
	var changed []string
	for key, value := range desired {
		merged, differs, err := mergeClaudeSetting(key, settings[key], value)
		if err != nil {
			return nil, nil, errors.New("invalid Claude user setting: " + key)
		}
		if differs {
			settings[key] = merged
			changed = append(changed, key)
		}
	}
	if len(changed) == 0 {
		return before, nil, nil
	}
	slices.Sort(changed)
	after, err := json.MarshalIndent(settings, "", "  ")
	return append(after, '\n'), changed, err
}

var errClaudeSettingType = errors.New("unexpected Claude setting type")

func mergeClaudeSetting(key string, before, desired json.RawMessage) (json.RawMessage, bool, error) {
	if key != "vimInsertModeRemaps" {
		differs, err := claudeScalarDiffers(before, desired)
		return desired, differs, err
	}
	current := make(map[string]json.RawMessage)
	if len(before) != 0 && (json.Unmarshal(before, &current) != nil || current == nil) {
		return nil, false, errClaudeSettingType
	}
	var remaps map[string]json.RawMessage
	if err := json.Unmarshal(desired, &remaps); err != nil {
		return nil, false, err
	}
	changed := len(before) == 0
	for pair, value := range remaps {
		differs, err := claudeScalarDiffers(current[pair], value)
		if err != nil {
			return nil, false, err
		}
		if differs {
			current[pair], changed = value, true
		}
	}
	if !changed {
		return before, false, nil
	}
	after, err := json.Marshal(current)
	return after, true, err
}

func claudeScalarDiffers(before, desired json.RawMessage) (bool, error) {
	if len(before) == 0 {
		return true, nil
	}
	var current, expected any
	if json.Unmarshal(before, &current) != nil || json.Unmarshal(desired, &expected) != nil ||
		reflect.TypeOf(current) != reflect.TypeOf(expected) {
		return false, errClaudeSettingType
	}
	return current != expected, nil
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
