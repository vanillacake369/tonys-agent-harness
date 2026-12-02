package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestConfigureClaudeMergesUserSettings(t *testing.T) {
	root := temp(t)
	path := filepath.Join(root, "settings.json")
	before := `{
  "env": {"FIXTURE": "local"},
  "permissions": {"deny": ["Bash(example)"]},
  "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "fixture"}]}]},
  "vimInsertModeRemaps": {"jk": "<Esc>"},
  "statusLine": {"type": "command", "command": "old-fixture", "padding": 2}
}`
	put(t, path, before)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	harness := "/tmp/harness's bin/harness"
	result, err := ConfigureClaude(harness)
	must(t, err)
	if !result.Changed || result.Path != path || result.Backup == "" {
		t.Fatalf("unexpected configuration result: %+v", result)
	}
	backup, err := os.ReadFile(result.Backup)
	must(t, err)
	info, err := os.Stat(result.Backup)
	must(t, err)
	if string(backup) != before || info.Mode().Perm() != 0600 {
		t.Fatal("original settings were not backed up privately")
	}
	updated, err := os.ReadFile(path)
	must(t, err)
	var prior, settings map[string]json.RawMessage
	must(t, json.Unmarshal([]byte(before), &prior))
	must(t, json.Unmarshal(updated, &settings))
	for _, key := range []string{"hooks", "env", "permissions"} {
		var first, second bytes.Buffer
		must(t, json.Compact(&first, prior[key]))
		must(t, json.Compact(&second, settings[key]))
		if !bytes.Equal(first.Bytes(), second.Bytes()) {
			t.Fatalf("unrelated setting changed: %s", key)
		}
	}
	if string(settings["editorMode"]) != `"vim"` || string(settings["spinnerTipsEnabled"]) != "false" {
		t.Fatal("terminal preferences missing")
	}
	var remaps map[string]string
	must(t, json.Unmarshal(settings["vimInsertModeRemaps"], &remaps))
	if remaps["jj"] != "<Esc>" || remaps["jk"] != "<Esc>" {
		t.Fatalf("unexpected Vim remaps: %v", remaps)
	}
	var status map[string]any
	must(t, json.Unmarshal(settings["statusLine"], &status))
	if status["command"] != `'/tmp/harness'"'"'s bin/harness' provider claude-statusline` ||
		status["padding"] != float64(2) || status["hideVimModeIndicator"] != true {
		t.Fatalf("unexpected status line: %v", status)
	}
	again, err := ConfigureClaude(harness)
	must(t, err)
	if again.Changed || again.Backup != "" {
		t.Fatalf("reapplying settings modified the file: %+v", again)
	}
}

func TestConfigureClaudePreservesInvalidSettingsAndSymlinks(t *testing.T) {
	root := temp(t)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	path := filepath.Join(root, "settings.json")
	put(t, path, `{"env":`)
	if _, err := ConfigureClaude("/tmp/harness"); err == nil {
		t.Fatal("invalid settings were accepted")
	}
	invalid, err := os.ReadFile(path)
	must(t, err)
	if string(invalid) != `{"env":` {
		t.Fatal("invalid settings changed")
	}
	must(t, os.Remove(path))
	target := filepath.Join(root, "external.json")
	put(t, target, `{"theme":"dark"}`)
	must(t, os.Symlink(target, path))
	if _, err = ConfigureClaude("/tmp/harness"); err == nil {
		t.Fatal("unmanaged settings link was accepted")
	}
	link, err := os.Readlink(path)
	must(t, err)
	if link != target {
		t.Fatal("unmanaged settings link changed")
	}
}

func TestConfigureClaudePreservesUnmanagedRenderer(t *testing.T) {
	root := temp(t)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	script := filepath.Join(root, "statusline.py")
	put(t, script, "# Personal renderer\n")
	_, err := ConfigureClaude("/tmp/harness")
	must(t, err)
	contents, err := os.ReadFile(script)
	must(t, err)
	if string(contents) != "# Personal renderer\n" {
		t.Fatal("custom renderer changed")
	}
}

func TestConfigureClaudeCleansExactLegacyRules(t *testing.T) {
	root := temp(t)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	target := filepath.Join(root, "hooks", "subagent-statusline.sh")
	before, err := json.Marshal(map[string]any{
		"subagentStatusLine": map[string]string{"type": "command", "command": target},
		"permissions": map[string][]string{
			"allow": {"Read(*)", "Glob(*)", "Grep(*)", "Edit(*)", "Write(*)", "NotebookEdit(*)", "Edit(/src/**)"},
			"deny":  {"Read(*)"}, "ask": {"Write(*)"},
		},
	})
	must(t, err)
	path := filepath.Join(root, "settings.json")
	put(t, path, string(before))
	result, err := ConfigureClaude("/tmp/harness")
	must(t, err)
	var settings map[string]json.RawMessage
	updated, err := os.ReadFile(result.Path)
	must(t, err)
	must(t, json.Unmarshal(updated, &settings))
	if _, ok := settings["subagentStatusLine"]; ok {
		t.Fatal("missing legacy status line persisted")
	}
	var permissions map[string][]string
	must(t, json.Unmarshal(settings["permissions"], &permissions))
	for key, want := range map[string]string{"allow": "Edit(/src/**)", "deny": "Read(*)", "ask": "Write(*)"} {
		got := permissions[key]
		if len(got) != 1 || got[0] != want {
			t.Fatalf("unexpected %s rules: %v", key, got)
		}
	}
	put(t, target, "#!/bin/sh\n")
	put(t, path, string(before))
	_, err = ConfigureClaude("/tmp/harness")
	must(t, err)
	updated, err = os.ReadFile(path)
	must(t, err)
	if !bytes.Contains(updated, []byte(target)) {
		t.Fatal("existing legacy command was removed")
	}
}
