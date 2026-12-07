package provider

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"tonys-agent-harness/core"
)

//go:embed claude-settings-defaults.json
var claudeDefaults string

func claudeDefaultSettings() map[string]json.RawMessage {
	var settings map[string]json.RawMessage
	if json.Unmarshal([]byte(claudeDefaults), &settings) != nil {
		panic("invalid embedded Claude defaults")
	}
	return settings
}

func validateClaudePreferences(desired map[string]json.RawMessage) error {
	for key, value := range desired {
		if !validClaudePreference(key, value) {
			return errors.New("unsupported Claude settings declaration")
		}
	}
	return nil
}

func validClaudePreference(key string, raw json.RawMessage) bool {
	switch key {
	case "editorMode":
		var value string
		return json.Unmarshal(raw, &value) == nil && (value == "vim" || value == "normal")
	case "spinnerTipsEnabled":
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return false
		}
		_, ok := value.(bool)
		return ok
	case "vimInsertModeRemaps":
		remaps, err := parseSettingsObject(raw)
		if err != nil || raw == nil {
			return false
		}
		for _, entry := range remaps.members {
			var value string
			if entry.key != "jj" || json.Unmarshal(remaps.value(entry), &value) != nil || value != "<Esc>" {
				return false
			}
		}
		return true
	default:
		return false
	}
}

/*
관리 키를 병합하기 전에 사용자 콜백의 출처를 확인한다.
관리 값이 같거나 병합할 수 없으면 원본을 다시 직렬화하지 않는다.
*/
func mergeClaudeSettings(change core.NativeMerge, desired map[string]json.RawMessage) ([]byte, []string, error) {
	source, err := parseSettingsObject(change.Before)
	if err != nil {
		return nil, nil, err
	}
	edits := make(map[string]json.RawMessage)
	for _, key := range slices.Sorted(maps.Keys(desired)) {
		before, want := source.get(key), desired[key]
		after, err := mergeClaudePreference(key, before, want, change)
		if err != nil {
			return nil, nil, err
		}
		if !bytes.Equal(after, before) {
			edits[key] = after
		}
	}
	if len(edits) == 0 {
		return change.Before, nil, nil
	}
	keys := slices.Sorted(maps.Keys(edits))
	after := source.update(edits)
	if change.Before == nil {
		after = append(after, '\n')
	}
	return after, keys, nil
}

func mergeClaudePreference(
	key string, before, desired json.RawMessage, change core.NativeMerge,
) (json.RawMessage, error) {
	if key == "statusLine" {
		return migrateClaudeStatusLine(before, desired, change)
	}
	if !validClaudePreference(key, desired) {
		return nil, errors.New("unsupported Claude settings declaration")
	}
	if key == "vimInsertModeRemaps" {
		object, err := parseSettingsObject(before)
		if err != nil {
			return nil, errors.New("invalid Claude Vim remaps")
		}
		return mergeClaudeObject(object, desired, false)
	}
	return mergeClaudeScalar(before, desired)
}

func mergeClaudeScalar(before, desired json.RawMessage) (json.RawMessage, error) {
	desired = bytes.TrimSpace(desired)
	if before == nil {
		return desired, nil
	}
	switch before[0] {
	case '"':
		var old, next string
		if desired[0] != '"' || json.Unmarshal(before, &old) != nil || json.Unmarshal(desired, &next) != nil {
			return nil, errors.New("invalid Claude setting type")
		}
		if old == next {
			return before, nil
		}
	case 't', 'f':
		if desired[0] != 't' && desired[0] != 'f' {
			return nil, errors.New("invalid Claude setting type")
		}
	default:
		return nil, errors.New("invalid Claude setting type")
	}
	return desired, nil
}

func mergeClaudeObject(object settingsObject, desired json.RawMessage, migrating bool) (json.RawMessage, error) {
	next, err := parseSettingsObject(desired)
	if err != nil {
		return nil, err
	}
	edits := make(map[string]json.RawMessage)
	for _, member := range next.members {
		before := object.get(member.key)
		after, err := mergeClaudeScalar(before, next.value(member))
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(after, before) {
			edits[member.key] = after
		}
	}
	if migrating && bytes.Equal(object.get("hideVimModeIndicator"), []byte("true")) {
		edits["hideVimModeIndicator"] = nil
	}
	if len(edits) == 0 && object.missing {
		return desired, nil
	}
	return object.update(edits), nil
}
