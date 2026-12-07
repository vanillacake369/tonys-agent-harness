package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"unicode/utf8"
)

type jsonMember struct {
	key                            string
	start, keyEnd, valueStart, end int
}

type settingsObject struct {
	raw     []byte
	members []jsonMember
	fields  map[string]int
	open    int
	missing bool
}

var errSettingsObject = errors.New("provider settings must be a valid JSON object without duplicate keys")

/*
JSON 문법을 먼저 검증한 뒤 바이트 범위를 찾는다.
다른 키의 순서와 표현을 보존하고 큰 비관리 값은 복사하지 않는다.
*/
func parseSettingsObject(raw []byte) (settingsObject, error) {
	if raw == nil {
		return settingsObject{raw: []byte("{}"), open: 1, missing: true}, nil
	}
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return settingsObject{}, errSettingsObject
	}
	open := skipJSONSeparators(raw, 0) + 1
	if raw[open-1] != '{' {
		return settingsObject{}, errSettingsObject
	}
	out := settingsObject{raw: raw, open: open, fields: make(map[string]int)}
	for start := skipJSONSeparators(raw, open); raw[start] != '}'; {
		keyEnd := jsonStringEnd(raw, start)
		var key string
		if json.Unmarshal(raw[start:keyEnd], &key) != nil {
			return settingsObject{}, errSettingsObject
		}
		if _, exists := out.fields[key]; exists {
			return settingsObject{}, errSettingsObject
		}
		out.fields[key] = len(out.members)
		colon := skipJSONSeparators(raw, keyEnd)
		valueStart := skipJSONSeparators(raw, colon+1)
		end := jsonValueEnd(raw, valueStart)
		out.members = append(out.members, jsonMember{key, start, keyEnd, valueStart, end})
		start = skipJSONSeparators(raw, end)
	}
	return out, nil
}

func skipJSONSeparators(raw []byte, i int) int {
	for raw[i] == ',' || raw[i] == ' ' || raw[i] == '\n' || raw[i] == '\r' || raw[i] == '\t' {
		i++
	}
	return i
}

func jsonStringEnd(raw []byte, start int) int {
	for end := start + 1; ; end++ {
		end += bytes.IndexByte(raw[end:], '"')
		previous := end - 1
		for raw[previous] == '\\' {
			previous--
		}
		if (end-previous)%2 == 1 {
			return end + 1
		}
	}
}

func jsonValueEnd(raw []byte, start int) int {
	depth := 0
	for i := start; ; i++ {
		switch raw[i] {
		case '"':
			i = jsonStringEnd(raw, i) - 1
		case '{', '[':
			depth++
		case '}', ']', ',':
			if depth == 0 {
				return start + len(bytes.TrimRight(raw[start:i], " \t\r\n"))
			}
			if raw[i] != ',' {
				depth--
			}
		}
	}
}

func (o settingsObject) value(member jsonMember) json.RawMessage {
	return o.raw[member.valueStart:member.end]
}

func (o settingsObject) get(key string) json.RawMessage {
	index, exists := o.fields[key]
	if !exists {
		return nil
	}
	return o.value(o.members[index])
}

// update replaces values, appends new members, and removes members mapped to nil.
func (o settingsObject) update(edits map[string]json.RawMessage) []byte {
	if len(edits) == 0 {
		return o.raw
	}
	size := len(o.raw)
	for key, value := range edits {
		size += len(key) + len(value) + 8
	}
	out := make([]byte, 0, size)
	out = append(out, o.raw[:o.open]...)
	offset, kept := o.open, 0
	separator, colon := []byte(" "), []byte(": ")
	for _, member := range o.members {
		separator = o.raw[offset:member.start]
		colon = o.raw[member.keyEnd:member.valueStart]
		offset = member.end
		replacement, changed := edits[member.key]
		if changed && replacement == nil {
			continue
		}
		out = appendJSONSeparator(out, separator, kept != 0)
		out = append(out, o.raw[member.start:member.valueStart]...)
		if !changed {
			replacement = o.value(member)
		}
		out = append(out, replacement...)
		kept++
	}
	for _, key := range slices.Sorted(maps.Keys(edits)) {
		if _, exists := o.fields[key]; exists || edits[key] == nil {
			continue
		}
		out = appendJSONSeparator(out, separator, kept != 0)
		encoded, _ := json.Marshal(key)
		out = append(out, encoded...)
		out = append(out, colon...)
		out = append(out, edits[key]...)
		kept++
	}
	return append(out, o.raw[offset:]...)
}

func appendJSONSeparator(out, separator []byte, hasPrevious bool) []byte {
	comma := bytes.IndexByte(separator, ',')
	if comma >= 0 && !hasPrevious {
		out = append(out, separator[:comma]...)
		return append(out, separator[comma+1:]...)
	}
	if comma < 0 && hasPrevious {
		out = append(out, ',')
	}
	return append(out, separator...)
}
