package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfigureClaudeMergesUserSettings(t *testing.T) {
	root := claudeFixture(t)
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
	result, err := ConfigureClaude(false)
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
	if status["command"] != "old-fixture" || status["padding"] != float64(2) || len(status) != 3 {
		t.Fatalf("status line changed: %v", status)
	}
	again, err := ConfigureClaude(false)
	must(t, err)
	if again.Changed || again.Backup != "" {
		t.Fatalf("reapplying settings modified the file: %+v", again)
	}
}

func TestConfigureClaudePreservesInvalidSettingsAndSymlinks(t *testing.T) {
	root := claudeFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	path := filepath.Join(root, "settings.json")
	put(t, path, `{"env":`)
	if _, err := ConfigureClaude(false); err == nil {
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
	if _, err = ConfigureClaude(false); err == nil {
		t.Fatal("unmanaged settings link was accepted")
	}
	link, err := os.Readlink(path)
	must(t, err)
	if link != target {
		t.Fatal("unmanaged settings link changed")
	}
}

func TestConfigureClaudePreservesUnmanagedRenderer(t *testing.T) {
	root := claudeFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	script := filepath.Join(root, "statusline.py")
	put(t, script, "# Personal renderer\n")
	_, err := ConfigureClaude(false)
	must(t, err)
	contents, err := os.ReadFile(script)
	must(t, err)
	if string(contents) != "# Personal renderer\n" {
		t.Fatal("custom renderer changed")
	}
}

func TestConfigureClaudePreservesUnmanagedLegacyValues(t *testing.T) {
	root := claudeFixture(t)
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
	result, err := ConfigureClaude(false)
	must(t, err)
	var settings map[string]json.RawMessage
	updated, err := os.ReadFile(result.Path)
	must(t, err)
	must(t, json.Unmarshal(updated, &settings))
	if _, ok := settings["subagentStatusLine"]; !ok {
		t.Fatal("unmanaged status line was removed")
	}
	var permissions map[string][]string
	must(t, json.Unmarshal(settings["permissions"], &permissions))
	for key, want := range map[string]string{"deny": "Read(*)", "ask": "Write(*)"} {
		got := permissions[key]
		if len(got) != 1 || got[0] != want {
			t.Fatalf("unexpected %s rules: %v", key, got)
		}
	}
	if len(permissions["allow"]) != 7 {
		t.Fatal("unmanaged permission rules were removed")
	}
	put(t, target, "#!/bin/sh\n")
	put(t, path, string(before))
	_, err = ConfigureClaude(false)
	must(t, err)
	updated, err = os.ReadFile(path)
	must(t, err)
	if !bytes.Contains(updated, []byte(target)) {
		t.Fatal("existing legacy command was removed")
	}
}

func claudeFixture(t testing.TB) string {
	t.Helper()
	c := fixtureConfig(t)
	t.Setenv("HARNESS_REPO", c.repo)
	putClaudeDeclaration(t, c.repo,
		`"editorMode":"vim","spinnerTipsEnabled":false,"vimInsertModeRemaps":{"jj":"<Esc>"}`)
	return filepath.Join(filepath.Dir(c.repo), "claude")
}

func putClaudeDeclaration(t testing.TB, repo, settings string) {
	t.Helper()
	put(t, filepath.Join(repo, "provider/provider-catalog.json"),
		`{"providers":[{"name":"claude","settings":{`+settings+`}}]}`)
}

func TestConfigureClaudeUsesDeclarationAndKeepsSemanticNoOp(t *testing.T) {
	root := claudeFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	putClaudeDeclaration(t, os.Getenv("HARNESS_REPO"),
		`"editorMode":"normal","spinnerTipsEnabled":false,"vimInsertModeRemaps":{"jj":"<Esc>"}`)
	path := filepath.Join(root, "settings.json")
	before := `{ "spinnerTipsEnabled" : false, "editorMode": "normal",` +
		` "vimInsertModeRemaps":{"jj":"<Esc>"} }`
	put(t, path, before)
	stamp := time.Unix(100, 0)
	must(t, os.Chtimes(path, stamp, stamp))
	result, err := ConfigureClaude(false)
	must(t, err)
	after, err := os.ReadFile(path)
	must(t, err)
	info, err := os.Stat(path)
	must(t, err)
	if result.Changed || result.Backup != "" || string(after) != before || !info.ModTime().Equal(stamp) {
		t.Fatal("semantic no-op wrote settings or backup")
	}
}

func TestConfigureClaudeRejectsInvalidDeclarationsAndManagedTypes(t *testing.T) {
	root := claudeFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	repo := os.Getenv("HARNESS_REPO")
	putClaudeDeclaration(t, repo, `"statusLine":{"command":"fixture"}`)
	if _, err := ConfigureClaude(false); err == nil {
		t.Fatal("status line declaration accepted")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("invalid declaration created the profile")
	}
	putClaudeDeclaration(t, repo, `"editorMode":"vim"`)
	path := filepath.Join(root, "settings.json")
	put(t, path, `{"editorMode":23}`)
	if _, err := ConfigureClaude(false); err == nil {
		t.Fatal("invalid user setting type overwritten")
	}
}

func TestClaudeConfigurationRetriesAndPreservesConcurrentEdit(t *testing.T) {
	root := claudeFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	path := filepath.Join(root, "settings.json")
	put(t, path, "{}")
	lock, err := openOperationLock(filepath.Join(root, ".harness-settings.lock"))
	must(t, err)
	_, err = ConfigureClaude(false)
	must(t, lock.Close())
	if err == nil || err.Error() != "operation busy" {
		t.Fatalf("unexpected concurrent result: %v", err)
	}
	updated, err := ConfigureClaude(false)
	must(t, err)
	if !updated.Changed || updated.Backup == "" {
		t.Fatal("retry did not apply exactly one change")
	}
	retry, err := ConfigureClaude(false)
	must(t, err)
	if retry.Changed || retry.Backup != "" {
		t.Fatal("converged retry wrote again")
	}
	before, err := os.ReadFile(path)
	must(t, err)
	const external = `{"theme":"external-edit"}`
	put(t, path, external)
	rootInfo, err := os.Lstat(root)
	must(t, err)
	if err = writeClaudeFile(path, before, []byte("{}"), rootInfo); err == nil {
		t.Fatal("concurrent edit was overwritten")
	}
	after, err := os.ReadFile(path)
	must(t, err)
	if string(after) != external {
		t.Fatal("external edit was lost")
	}
}

func BenchmarkClaudeSettingsPlan(b *testing.B) {
	declared := map[string]json.RawMessage{"editorMode": json.RawMessage(`"vim"`)}
	for _, size := range []int{2 << 10, 64 << 10, 1 << 20} {
		for _, sample := range []struct{ label, tail string }{
			{"missing", "}"},
			{"unchanged", `,"editorMode":"vim"}`},
			{"change", `,"editorMode":"normal"}`},
			{"invalid", `,"editorMode":10}`},
		} {
			b.Run(fmt.Sprintf("%d/%s", size, sample.label), func(b *testing.B) {
				input := []byte(`{"fixture":"` + strings.Repeat("a", size) + `"` + sample.tail)
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					_, keys, err := planClaudeSettings(input, declared)
					if (err != nil) != (sample.label == "invalid") ||
						(len(keys) == 1) != (sample.label == "missing" || sample.label == "change") {
						b.Fatal("unexpected plan")
					}
				}
			})
		}
	}
}

func TestClaudeDeclarationUsesExactJSONKeys(t *testing.T) {
	root := claudeFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	catalog := filepath.Join(os.Getenv("HARNESS_REPO"), "provider/provider-catalog.json")
	put(t, catalog, `{"providers":[{"Name":"claude","Settings":{"editorMode":"vim"}}]}`)
	if _, err := ConfigureClaude(false); err == nil {
		t.Fatal("mis-cased declaration was applied")
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatal("profile was created before rejecting catalog")
	}
}

func TestClaudeConfigurationRequiresCheckoutMarker(t *testing.T) {
	root := claudeFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	must(t, os.Remove(filepath.Join(os.Getenv("HARNESS_REPO"), "core/environment-public.txt")))
	if _, err := ConfigureClaude(false); err == nil {
		t.Fatal("catalog outside of a Harness checkout was accepted")
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatal("profile was created without a valid checkout")
	}
}

func TestClaudeConfigurationRejectsReplacedProfile(t *testing.T) {
	root := claudeFixture(t)
	path := filepath.Join(root, "settings.json")
	put(t, path, "{}")
	original, err := os.Lstat(root)
	must(t, err)
	must(t, os.Rename(root, root+"-original"))
	put(t, path, "{}")
	if err = writeClaudeFile(path, []byte("{}"), []byte(`{"editorMode":"vim"}`), original); err == nil {
		t.Fatal("configuration moved to a directory outside its lock")
	}
	after, err := os.ReadFile(path)
	must(t, err)
	if string(after) != "{}" {
		t.Fatal("replacement profile changed")
	}
}
