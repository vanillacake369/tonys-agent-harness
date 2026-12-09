package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"tonys-agent-harness/core"
)

func TestKiroSettingsMerge(t *testing.T) {
	before := []byte(`{
  "user": { "keep": 1 },
  "chat.statusLine.tui": {"usage":false,"model":false}
}
`)
	desired := map[string]json.RawMessage{"chat.statusLine.tui": json.RawMessage(`{"usage":true,"credits":true}`)}
	after, keys, err := mergeKiroSettings(core.NativeMerge{Before: before}, desired)
	if err != nil || len(keys) != 1 {
		t.Fatalf("merge: %s %v %v", after, keys, err)
	}
	var check map[string]json.RawMessage
	if err = json.Unmarshal(after, &check); err != nil ||
		!strings.Contains(string(after), `"model":false`) || !bytes.Contains(after, []byte(`"user": { "keep": 1 }`)) {
		t.Fatalf("unmanaged file member changed: %s (%v)", after, err)
	}
	second, keys, err := mergeKiroSettings(core.NativeMerge{Before: after}, desired)
	if err != nil || len(keys) != 0 || !bytes.Equal(after, second) {
		t.Fatalf("second merge rewrote bytes: %s %v %v", second, keys, err)
	}
}

func TestMCPMergeSafeguards(t *testing.T) {
	target := targetMCP("mcp.json", "", map[string]string{"alpha": "https://example.org/mcp"}, false)
	for _, tc := range []struct {
		name, input string
		conflict    bool
	}{
		{"other entry and top-level fields", `{"user":true,"mcpServers":{"other":{"command":"keep"}}}`, false},
		{"identical URL keeps user auto approval",
			`{"mcpServers":{"alpha":{"url":"https://example.org/mcp","autoApprove":["existing"]}}}`, false},
		{"different URL", `{"mcpServers":{"alpha":{"url":"https://different.example/mcp"}}}`, true},
		{"stdio command", `{"mcpServers":{"alpha":{"command":"existing","url":"https://example.org/mcp"}}}`, true},
		{"duplicate container", `{"mcpServers":{},"mcpServers":{}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after, keys, err := target.Merge(core.NativeMerge{Before: []byte(tc.input), Owned: true}, target.MCP)
			if (err != nil) != tc.conflict {
				t.Fatalf("merge: %s %v %v", after, keys, err)
			}
			if tc.name == "identical URL keeps user auto approval" &&
				(len(keys) != 0 || !bytes.Equal(after, []byte(tc.input))) {
				t.Fatalf("matching endpoint changed the user entry: %s", after)
			}
			if tc.name == "other entry and top-level fields" &&
				(!strings.Contains(string(after), `"other":{"command":"keep"}`) ||
					!strings.Contains(string(after), `"autoApprove":[]`)) {
				t.Fatalf("merge dropped unmanaged content or added implicit approvals: %s", after)
			}
		})
	}
}

func TestKiroMCPConflictKeys(t *testing.T) {
	target := targetMCP("mcp.json", "", map[string]string{
		"alpha": "https://example.org/alpha",
		"beta":  "https://example.org/beta",
		"gamma": "https://example.org/gamma",
	}, false)
	before := []byte(`{"mcpServers":{
		"beta":{"type":"stdio","command":"fixture","args":["synthetic-arg"]},
		"alpha":{"url":"https://different.example/alpha","headers":{"X-Test":"synthetic-value"}}
	}}`)
	after, keys, err := target.Merge(core.NativeMerge{Before: before}, target.MCP)
	var conflict *core.NativeMCPConflict
	if !errors.As(err, &conflict) || after != nil || len(keys) != 0 ||
		!slices.Equal(conflict.Keys, []string{"mcpServers.alpha", "mcpServers.beta"}) ||
		strings.Contains(err.Error(), "synthetic") || strings.Contains(err.Error(), "different.example") {
		t.Fatalf("unexpected merge result: %s %v %v", after, keys, err)
	}
}

func TestKiroHomeMatchesNativeOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, override := range []string{"", "relative", "/", home, filepath.Dir(home)} {
		t.Setenv("KIRO_HOME", override)
		got, err := kiroHome()
		if err != nil || got != filepath.Join(home, ".kiro") {
			t.Errorf("override %q resolved to %q, err=%v", override, got, err)
		}
	}
	override := filepath.Join(home, "custom")
	t.Setenv("KIRO_HOME", override)
	got, err := kiroHome()
	if err != nil || got != override {
		t.Fatalf("absolute child override: %q (%v)", got, err)
	}
}

func TestOwnedMCPUpdateRefusesUserCredentials(t *testing.T) {
	target := targetMCP("mcp.json", "", map[string]string{"alpha": "https://new.example/mcp"}, false)
	old := map[string]json.RawMessage{
		"mcpServers.alpha": json.RawMessage(`{"url":"https://old.example/mcp","autoApprove":[]}`),
	}
	before := []byte(`{"mcpServers":{"alpha":{"url":"https://old.example/mcp","autoApprove":["user-approved"]}}}`)
	if _, _, err := target.Merge(core.NativeMerge{Before: before, PreviousMCP: old}, target.MCP); err == nil {
		t.Fatal("existing approval would be sent to the new endpoint")
	}
}
