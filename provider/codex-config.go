package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

const codexStatusLineKey = "tui.status_line"

var codexEndpointKey = regexp.MustCompile(`^mcp_servers\.[a-zA-Z0-9_-]+\.url$`)

type codexSetting struct {
	path     []string
	value    any
	existing bool
}

type codexEdit struct {
	start   int
	end     int
	content []byte
}

func mergeCodexConfig(before []byte, desired map[string]json.RawMessage, owned bool,
	previous ...map[string]json.RawMessage) ([]byte, []string, error) {
	if len(desired) == 0 {
		return before, nil, nil
	}
	var original map[string]any
	if err := toml.Unmarshal(before, &original); err != nil {
		return nil, nil, errors.New("invalid Codex TOML configuration")
	}
	var prior map[string]json.RawMessage
	if len(previous) != 0 {
		prior = previous[0]
	}
	var settings, keys, err = codexChanges(original, desired, owned, prior)
	if err != nil {
		return nil, nil, err
	}
	if len(settings) == 0 {
		return before, nil, nil
	}

	/*
	 * 사용자 주석과 서식을 보존하기 위해 원본에서 확인한 위치만 편집한다.
	 * 결과를 다시 파싱해 값이 올바른 표에 들어갔는지 확인한다.
	 * 검증에 실패하면 후보를 반환하지 않는다.
	 */
	var after, editErr = editCodexConfig(before, original, settings)
	if editErr != nil {
		return nil, nil, editErr
	}
	var candidate map[string]any
	if err := toml.Unmarshal(after, &candidate); err != nil {
		return nil, nil, errors.New("Codex TOML configuration cannot be merged without changing its layout")
	}
	for _, setting := range settings {
		var parent, ok = codexParent(candidate, setting.path)
		if !ok || !reflect.DeepEqual(parent[setting.path[len(setting.path)-1]], setting.value) {
			return nil, nil, errors.New("Codex TOML merge could not be verified")
		}
	}
	return after, keys, nil
}

func codexChanges(
	config map[string]any, desired map[string]json.RawMessage, owned bool, previous map[string]json.RawMessage,
) ([]codexSetting, []string, error) {
	var settings []codexSetting
	var keys []string
	for _, key := range slices.Sorted(maps.Keys(desired)) {
		var statusLine = key == codexStatusLineKey
		if !statusLine && !codexEndpointKey.MatchString(key) {
			return nil, nil, errors.New("unsupported Codex setting")
		}
		var value any
		if err := json.Unmarshal(desired[key], &value); err != nil || !validCodexValue(statusLine, value) {
			return nil, nil, fmt.Errorf("invalid value for Codex setting %s", key)
		}
		var path = strings.Split(key, ".")
		var parent, ok = codexParent(config, path)
		if !ok {
			return nil, nil, fmt.Errorf("Codex setting %s has an incompatible parent", key)
		}
		var current, exists = parent[path[len(path)-1]]
		if !statusLine && !validCodexHTTPServer(parent) {
			return nil, nil, fmt.Errorf("Codex setting %s conflicts with existing transport", key)
		}
		if exists && reflect.DeepEqual(current, value) {
			continue
		}
		/*
		 * 재승인된 주소는 Harness가 쓴 주소만 들어 있는 엔트리에서 교체한다.
		 * 사용자 자격증명이나 권한 설정을 새 주소로 전달할 수 있는 경우에는 중단한다.
		 */
		var conflictsWithStatusLine = statusLine && exists && !owned
		var conflictsWithServer = !statusLine && len(parent) > 0 && !isPriorCodexEndpoint(parent, previous[key])
		if conflictsWithStatusLine || conflictsWithServer {
			return nil, nil, fmt.Errorf("Codex setting %s conflicts with existing configuration", key)
		}
		settings = append(settings, codexSetting{path: path, value: value, existing: exists})
		keys = append(keys, key)
	}
	return settings, keys, nil
}

func validCodexHTTPServer(server map[string]any) bool {
	for _, field := range []string{"command", "args", "env", "env_vars", "cwd"} {
		if _, exists := server[field]; exists {
			return false
		}
	}
	return true
}

func isPriorCodexEndpoint(server map[string]any, previous json.RawMessage) bool {
	var expected string
	return len(server) == 1 && json.Unmarshal(previous, &expected) == nil && server["url"] == expected
}

func validCodexValue(statusLine bool, value any) bool {
	if !statusLine {
		var url, ok = value.(string)
		return ok && url != ""
	}
	var items, ok = value.([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		var text, isString = item.(string)
		if !isString || text == "" {
			return false
		}
	}
	return true
}

func codexParent(config map[string]any, path []string) (map[string]any, bool) {
	for _, part := range path[:len(path)-1] {
		var child, exists = config[part]
		if !exists {
			return nil, true
		}
		var ok bool
		config, ok = child.(map[string]any)
		if !ok {
			return nil, false
		}
	}
	return config, true
}

func editCodexConfig(before []byte, original map[string]any, settings []codexSetting) ([]byte, error) {
	var edits []codexEdit
	var newTables []byte
	var newline = "\n"
	if i := bytes.IndexByte(before, '\n'); i > 0 && before[i-1] == '\r' {
		newline = "\r\n"
	}
	for _, setting := range settings {
		var value, err = toml.Marshal(map[string]any{"value": setting.value})
		if err != nil {
			return nil, errors.New("Codex setting could not be encoded")
		}
		value = bytes.TrimSuffix(bytes.TrimPrefix(value, []byte("value = ")), []byte("\n"))
		var edit, located, editErr = locateCodexEdit(before, original, setting, value, newline)
		if editErr != nil {
			return nil, editErr
		}
		if located {
			edits = append(edits, edit)
			continue
		}
		if len(newTables) > 0 {
			newTables = append(newTables, newline...)
		}
		var parent = strings.Join(setting.path[:len(setting.path)-1], ".")
		var leaf = setting.path[len(setting.path)-1]
		newTables = append(newTables, "["+parent+"]"+newline+leaf+" = "+string(value)+newline...)
	}

	slices.SortStableFunc(edits, func(left, right codexEdit) int { return left.start - right.start })
	var after = make([]byte, 0, len(before)+len(newTables))
	var cursor int
	for _, edit := range edits {
		after = append(after, before[cursor:edit.start]...)
		after = append(after, edit.content...)
		cursor = edit.end
	}
	after = append(after, before[cursor:]...)
	if len(newTables) > 0 && len(after) > 0 {
		if after[len(after)-1] != '\n' {
			after = append(after, newline...)
		}
		after = append(after, newline...)
	}
	return append(after, newTables...), nil
}

func locateCodexEdit(
	before []byte, original map[string]any, setting codexSetting, value []byte, newline string,
) (codexEdit, bool, error) {
	var parent, _ = codexParent(original, setting.path)
	if parent == nil {
		return codexEdit{}, false, nil
	}
	var parser = unstable.Parser{KeepComments: true}
	parser.Reset(before)
	var parentPath = setting.path[:len(setting.path)-1]
	var section, parts []string
	for parser.NextExpression() {
		var node = parser.Expression()
		switch node.Kind {
		case unstable.Table, unstable.ArrayTable:
			var end int
			section, end = codexNodeKey(node, section[:0])
			if !setting.existing && node.Kind == unstable.Table && slices.Equal(section, parentPath) {
				return insertCodexSetting(before, end, setting.path[len(section):], value, newline), true, nil
			}
		case unstable.KeyValue:
			var keyEnd int
			parts, keyEnd = codexNodeKey(node, append(parts[:0], section...))
			var expressionEnd = int(node.Raw.Offset + node.Raw.Length)
			if setting.existing && slices.Equal(parts, setting.path) {
				return replaceCodexValue(before, node, keyEnd, value)
			}
			var sharesParent = len(parts) >= len(parentPath) && slices.Equal(parts[:len(parentPath)], parentPath)
			if !setting.existing && len(section) < len(parentPath) && sharesParent {
				return insertCodexSetting(before, expressionEnd, setting.path[len(section):], value, newline), true, nil
			}
		}
	}
	if parser.Error() != nil || setting.existing {
		return codexEdit{}, false, errors.New("Codex setting cannot be safely edited in its current TOML layout")
	}
	return codexEdit{}, false, nil
}

func codexNodeKey(node *unstable.Node, path []string) ([]string, int) {
	var end int
	for key := node.Key(); key.Next(); {
		var part = key.Node()
		path = append(path, string(part.Data))
		end = int(part.Raw.Offset + part.Raw.Length)
	}
	return path, end
}

func insertCodexSetting(before []byte, afterExpression int, path []string, value []byte, newline string) codexEdit {
	var line = bytes.IndexByte(before[afterExpression:], '\n')
	var offset = len(before)
	var prefix = newline
	if line >= 0 {
		offset = afterExpression + line + 1
		prefix = ""
	}
	var content = prefix + strings.Join(path, ".") + " = " + string(value) + newline
	return codexEdit{start: offset, end: offset, content: []byte(content)}
}

func replaceCodexValue(before []byte, node *unstable.Node, keyEnd int, value []byte) (codexEdit, bool, error) {
	current := node.Value()
	switch current.Kind {
	case unstable.String:
	case unstable.Array:
		for entries := current.Children(); entries.Next(); {
			if entries.Node().Kind != unstable.String {
				return codexEdit{}, false, errors.New("Codex status line contains comments or non-string items")
			}
		}
	default:
		return codexEdit{}, false, errors.New("Codex managed value has an incompatible type")
	}
	var end = int(node.Raw.Offset + node.Raw.Length)
	var _, originalValue, _ = bytes.Cut(before[keyEnd:end], []byte("="))
	var start = end - len(bytes.TrimLeft(originalValue, " \t"))
	return codexEdit{start: start, end: end, content: value}, true, nil
}
