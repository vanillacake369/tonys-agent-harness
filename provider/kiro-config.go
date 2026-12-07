package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	"tonys-agent-harness/core"
)

func mergeKiroSettings(change core.NativeMerge, desired map[string]json.RawMessage) ([]byte, []string, error) {
	doc, err := parseSettingsObject(change.Before)
	if err != nil {
		return nil, nil, err
	}
	updated := make(map[string]json.RawMessage)
	var changed []string
	for key, raw := range desired {
		value, err := kiroStatusLine(doc.get(key), raw)
		if err != nil {
			return nil, nil, err
		}
		if value != nil {
			updated[key] = value
			changed = append(changed, key)
		}
	}
	if len(changed) == 0 {
		return change.Before, nil, nil
	}
	slices.Sort(changed)
	return doc.update(updated), changed, nil
}

/*
Kiro는 statusLine의 dotted key를 JSON 최상위에 저장한다.
검토된 세그먼트만 갱신해 사용자 표시 항목을 함께 유지한다.
*/
func kiroStatusLine(before, raw json.RawMessage) (json.RawMessage, error) {
	current, err := parseSettingsObject(before)
	if err != nil {
		return nil, err
	}
	desired, err := parseSettingsObject(raw)
	if err != nil {
		return nil, err
	}
	changes := make(map[string]json.RawMessage)
	for key := range desired.fields {
		value := desired.get(key)
		existing := current.get(key)
		if existing != nil && !bytes.Equal(existing, []byte("true")) && !bytes.Equal(existing, []byte("false")) {
			return nil, errors.New("Kiro status line segment must be a boolean")
		}
		if !bytes.Equal(existing, value) {
			changes[key] = value
		}
	}
	if len(changes) == 0 {
		return nil, nil
	}
	return current.update(changes), nil
}
