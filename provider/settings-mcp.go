package provider

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"

	"tonys-agent-harness/core"
)

func targetMCP(file, path string, servers map[string]string, claude bool) core.NativeTarget {
	desired := make(map[string]json.RawMessage, len(servers))
	for name, endpoint := range servers {
		entry := map[string]any{"url": endpoint, "autoApprove": []string{}}
		if claude {
			entry = map[string]any{"url": endpoint, "type": "http"}
		}
		desired["mcpServers."+name], _ = json.Marshal(entry)
	}
	return core.NativeTarget{Kind: "mcp", Path: path, File: file, MCP: desired, PublicEndpoints: mcpEndpoints(servers),
		Merge: mergeJSONMCP}
}

func mcpEndpoints(servers map[string]string) []string {
	endpoints := make([]string, 0, len(servers))
	for name, endpoint := range servers {
		endpoints = append(endpoints, name+" "+endpoint)
	}
	slices.Sort(endpoints)
	return endpoints
}

/*
검토된 HTTP 서버만 추가한다. 기존 동일 서버의 권한 설정은 그대로 두고
다른 전송 방식이나 주소를 가진 같은 이름은 충돌로 처리한다.
*/
func mergeJSONMCP(change core.NativeMerge, desired map[string]json.RawMessage) ([]byte, []string, error) {
	doc, err := parseSettingsObject(change.Before)
	if err != nil {
		return nil, nil, err
	}
	servers, err := parseSettingsObject(doc.get("mcpServers"))
	if err != nil {
		return nil, nil, err
	}
	updates := make(map[string]json.RawMessage)
	var changed []string
	for key, raw := range desired {
		name := strings.TrimPrefix(key, "mcpServers.")
		current := servers.get(name)
		switch {
		case current == nil:
			updates[name], changed = raw, append(changed, key)
		case sameMCPServer(current, raw):
		case exactMCPServer(current, change.PreviousMCP[key]):
			updates[name], changed = raw, append(changed, key)
		default:
			return nil, nil, errors.New("conflicting existing MCP server: " + key)
		}
	}
	if len(changed) == 0 {
		return change.Before, nil, nil
	}
	slices.Sort(changed)
	return doc.update(map[string]json.RawMessage{"mcpServers": servers.update(updates)}), changed, nil
}

func exactMCPServer(current, previous json.RawMessage) bool {
	var actual, expected map[string]any
	if _, err := parseSettingsObject(current); err != nil {
		return false
	}
	return len(previous) != 0 && json.Unmarshal(current, &actual) == nil &&
		json.Unmarshal(previous, &expected) == nil && reflect.DeepEqual(actual, expected)
}

func sameMCPServer(existing, desired json.RawMessage) bool {
	current, err := parseSettingsObject(existing)
	if err != nil || current.get("command") != nil || current.get("args") != nil {
		return false
	}
	expected, err := parseSettingsObject(desired)
	if err != nil {
		return false
	}
	var before, after string
	if json.Unmarshal(current.get("url"), &before) != nil ||
		json.Unmarshal(expected.get("url"), &after) != nil || before != after {
		return false
	}
	if value := expected.get("type"); value != nil {
		var actual, kind string
		return json.Unmarshal(value, &kind) == nil &&
			json.Unmarshal(current.get("type"), &actual) == nil && actual == kind
	}
	return current.get("type") == nil
}
