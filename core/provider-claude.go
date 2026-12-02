package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
)

func readClaudeDeclarationAt(repo string) (map[string]json.RawMessage, error) {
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
			if pair != "jj" || replacement != "<Esc>" {
				return false
			}
		}
		return true
	}
	return false
}

var errClaudeRootChanged = errors.New("Claude configuration directory changed during update")

func sameClaudeRoot(path string, expected os.FileInfo) bool {
	current, err := os.Lstat(path)
	return err == nil && current.IsDir() && os.SameFile(current, expected)
}

func compareClaudeSettings(path string, before []byte, lockedRoot os.FileInfo) error {
	root := filepath.Dir(path)
	if !sameClaudeRoot(root, lockedRoot) {
		return errClaudeRootChanged
	}
	current, err := optionalClaudeSettings(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, before) || (current == nil) != (before == nil) {
		return errors.New("Claude settings changed during update; retry after saving your edits")
	}
	if !sameClaudeRoot(root, lockedRoot) {
		return errClaudeRootChanged
	}
	return nil
}

func claudeProfilePath() (string, error) {
	root := os.Getenv("CLAUDE_CONFIG_DIR")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".claude")
	}
	return filepath.Abs(root)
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
	if key != "vimInsertModeRemaps" && key != "statusLine" {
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
