package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeOutportCLI(t *testing.T) {
	integrationOnly(t)
	binary := outportScenarioBinary(t)
	c := fixtureConfig(t)
	home := temp(t)
	c.key = filepath.Join(home, "test-keys", "age.key")
	profile := filepath.Join(home, "custom profile")
	t.Setenv("HOME", home)
	t.Setenv("HARNESS_REPO", c.repo)
	t.Setenv("HARNESS_STATE", c.state)
	t.Setenv("HARNESS_VAULT", c.archive)
	t.Setenv("HARNESS_AGE_KEY", c.key)
	t.Setenv("CLAUDE_CONFIG_DIR", profile)
	put(t, filepath.Join(c.repo, "provider/provider-catalog.json"), `{
  "providers": [
    {"name": "claude", "skills_path": ".claude/skills", "settings":{
        "editorMode":"vim","vimInsertModeRemaps":{"jj":"<Esc>"},"spinnerTipsEnabled":false}},
    {"name": "codex", "skills_path": ".codex/skills", "default": true},
    {"name": "kiro", "skills_path": ".kiro/skills"}
  ]
}`)
	run := func(args ...string) string {
		t.Helper()
		output, err := exec.Command(binary, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, output)
		}
		return string(output)
	}
	out, err := setupInTerminal(binary, "empty\ncodex\n", "y\n\n")
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "Next: harness apply") {
		t.Fatalf("setup output: %s", out)
	}
	workspace := strings.TrimSpace(run("edit", "--path"))
	if start := strings.LastIndex(workspace, "EDIT: "); start >= 0 {
		workspace = workspace[start+len("EDIT: "):]
	}
	put(t, filepath.Join(workspace, "skill/example/SKILL.md"),
		"---\nname: example\ndescription: Synthetic fixture.\n---\n\nFixture.\n\n"+
			"```json composition\n{\"requires\":[],\"hints\":[]}\n```\n")
	run("apply", "--dry-run", "--verbose")
	run("apply")
	if exists(profile) || exists(providerMarker(c, "claude")) {
		t.Fatal("skill approval resulted in unrelated writes")
	}
	out, err = setupInTerminal(binary, "\n", "y\n")
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), profile) || !strings.Contains(string(out), "statusLine") {
		t.Fatalf("setup omitted the independent profile target or scope: %s", out)
	}
	run("setup")
	graph := run("graph", "--format", "json")
	archive, err := os.Stat(c.archive)
	must(t, err)
	preview := run("apply", "--dry-run", "--verbose", "--format", "json")
	requireOutportReport(t, preview, "PLANNED", "PLANNED")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "different profile"))
	asset, err := filepath.Glob(filepath.Join(filepath.Dir(binary), ".harness-assets", "*", "claude-statusline"))
	must(t, err)
	if len(asset) != 1 {
		t.Fatalf("expected one package asset: %v", asset)
	}
	must(t, os.Rename(asset[0], asset[0]+".missing"))
	failed := exec.Command(binary, "apply", "--format", "json")
	var failureOutput strings.Builder
	failed.Stdout = &failureOutput
	if err := failed.Run(); err == nil {
		t.Fatal("apply accepted a missing packaged renderer")
	}
	requireOutportReport(t, failureOutput.String(), "BLOCKED", "BLOCKED")
	unchanged, err := os.Stat(c.archive)
	must(t, err)
	if !os.SameFile(archive, unchanged) || !archive.ModTime().Equal(unchanged.ModTime()) ||
		graph != run("graph", "--format", "json") {
		t.Fatal("package preflight changed Vault or Runtime")
	}
	must(t, os.Rename(asset[0]+".missing", asset[0]))
	if exists(profile) {
		t.Fatal("setup or preview created the profile")
	}
	skip := run("apply", "--skip-provider", "claude", "--format", "json")
	requireOutportReport(t, skip, "UP_TO_DATE", "SKIPPED")
	if exists(profile) {
		t.Fatal("skip created the profile")
	}
	t.Run("prior phases", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("phase failure fixtures require an unprivileged UID")
		}
		checkOutportDeferredPhases(t, c, home, binary, profile)
		repaired := run("apply", "--skip-provider", "claude", "--format", "json")
		requireOutportReport(t, repaired, "APPLIED", "SKIPPED")
		if exists(profile) {
			t.Fatal("provider repair created the deferred profile")
		}
	})
	applied := run("apply", "--format", "json")
	requireOutportReport(t, applied, "APPLIED", "APPLIED")
	for _, key := range []string{"source_changed", "runtime_changed", "providers_changed"} {
		if !strings.Contains(applied, `"`+key+`":false`) {
			t.Fatalf("native-only apply reported an unrelated change: %s", applied)
		}
	}
	settings, err := os.Stat(filepath.Join(profile, "settings.json"))
	must(t, err)
	requireOutportReport(t, run("apply", "--format", "json"), "UP_TO_DATE", "UP_TO_DATE")
	current, err := os.Stat(filepath.Join(profile, "settings.json"))
	must(t, err)
	backup, err := filepath.Glob(filepath.Join(profile, ".settings.json.harness-backup-*"))
	must(t, err)
	now, err := os.Stat(c.archive)
	must(t, err)
	if !os.SameFile(settings, current) || !settings.ModTime().Equal(current.ModTime()) || len(backup) != 0 ||
		!os.SameFile(now, archive) || !archive.ModTime().Equal(now.ModTime()) ||
		graph != run("graph", "--format", "json") {
		t.Fatal("native-only apply or retry changed an unrelated file, inode or graph")
	}
}

func checkOutportDeferredPhases(t *testing.T, c config, home, binary, profile string) {
	t.Helper()
	failApply := func(t *testing.T, detail string) {
		t.Helper()
		cmd := exec.Command(binary, "apply", "--format", "json")
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err == nil || !strings.Contains(stderr.String(), detail) {
			t.Fatalf("expected %s: %v\n%s\n%s", detail, err, stdout.String(), stderr.String())
		}
		requireOutportReport(t, stdout.String(), "INCOMPLETE", "DEFERRED")
		if exists(profile) {
			t.Fatalf("Claude settings ran after %s", detail)
		}
	}
	t.Run("runtime cleanup", func(t *testing.T) {
		stale := filepath.Join(c.runtime, "generation-unwritable")
		put(t, filepath.Join(stale, "fixture"), "fixture")
		must(t, os.Chmod(stale, 0500))
		defer func() {
			must(t, os.Chmod(stale, 0700))
			must(t, os.RemoveAll(stale))
		}()
		failApply(t, "runtime activation or cleanup incomplete")
	})
	t.Run("provider links", func(t *testing.T) {
		skills := filepath.Join(home, ".codex", "skills")
		must(t, os.Remove(filepath.Join(skills, "example")))
		must(t, os.Chmod(skills, 0500))
		defer func() { must(t, os.Chmod(skills, 0700)) }()
		failApply(t, "runtime committed")
	})
}

func requireOutportReport(t *testing.T, output, outcome, result string) {
	t.Helper()
	var report struct {
		Outcome  string `json:"outcome"`
		Settings []struct {
			Name   string `json:"name"`
			Result string `json:"result"`
		} `json:"provider_settings"`
	}
	must(t, json.Unmarshal([]byte(output), &report))
	if report.Outcome != outcome || len(report.Settings) != 1 ||
		report.Settings[0].Name != "claude" || report.Settings[0].Result != result {
		t.Fatalf("unexpected settings result: %s", output)
	}
}

func outportScenarioBinary(t *testing.T) string {
	t.Helper()
	dir := temp(t)
	build := func(args ...string) {
		t.Helper()
		cmd := exec.Command("go", append([]string{"build", "-mod=readonly", "-trimpath"}, args...)...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build: %v\n%s", err, output)
		}
	}
	renderer := filepath.Join(dir, "claude-statusline")
	build("-o", renderer, "../claude-statusline")
	data, err := os.ReadFile(renderer)
	must(t, err)
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	destination := filepath.Join(dir, ".harness-assets", digest)
	must(t, os.MkdirAll(destination, 0700))
	must(t, os.Rename(renderer, filepath.Join(destination, "claude-statusline")))
	binary := filepath.Join(dir, "harness")
	binding := "-X tonys-agent-harness/core.rendererPackageBinding=harness-statusline-sha256=" + digest
	build("-ldflags", binding, "-o", binary, "..")
	return binary
}

func TestClaudeOutportConflictAndRetry(t *testing.T) {
	c := fixtureConfig(t)
	other := fixtureConfig(t)
	profile := filepath.Join(temp(t), "profile's files")
	legacy := filepath.Join(temp(t), "previous harness")
	put(t, legacy, "#!/bin/sh\n")
	must(t, os.Chmod(legacy, 0700))
	statusPath := filepath.Join(profile, "settings.json")
	settings := fmt.Sprintf(`{"statusLine":{"type":"command","command":%q,"padding":3},
  "vimInsertModeRemaps":{"kk":"<Esc>"},"hooks":{"keep":true},"permissions":{"keep":true},
  "mcpServers":{"keep":true},"subagentStatusLine":{"keep":true}}`,
		shellClaudePath(legacy)+" provider claude-statusline")
	put(t, statusPath, settings)
	selection, err := chooseClaudeProfile(c, profile, legacy)
	must(t, err)
	must(t, writeClaudeSelection(c, selection))

	data := []byte("fixture renderer")
	r := claudeRenderer{data: data, digest: fmt.Sprintf("%x", sha256.Sum256(data))}
	plan := func(state config) (claudeOutport, error) {
		var desired map[string]json.RawMessage
		must(t, json.Unmarshal([]byte(`{"editorMode":"vim","vimInsertModeRemaps":{"jj":"<Esc>"}}`), &desired))
		return calculateClaudeOutport(state, selection, r, desired)
	}
	p, err := plan(c)
	must(t, err)
	if p.result.Result != "PLANNED" || exists(p.result.Renderer) || exists(filepath.Join(profile, claudeLockName)) {
		t.Fatalf("preview made writes: %+v", p.result)
	}
	must(t, p.installRenderer(p.root))
	if _, err := plan(other); err == nil || !strings.Contains(err.Error(), "another Harness state") {
		t.Fatalf("another state would replace the same profile: %v", err)
	}
	edited := strings.Replace(settings, `"padding":3`, `"padding":9`, 1)
	put(t, statusPath, edited)
	if err = p.writeSettings(p.root); err == nil || !strings.Contains(err.Error(), "changed during update") {
		t.Fatalf("settings phase accepted concurrent edits: %v", err)
	}
	current, err := os.ReadFile(statusPath)
	must(t, err)
	if string(current) != edited || !exists(p.result.Renderer) {
		t.Fatal("failed settings phase lost the prior callback, user edit or installed artifact")
	}
	p, err = plan(c)
	must(t, err)
	must(t, p.apply(c))
	current, err = os.ReadFile(statusPath)
	must(t, err)
	var applied struct {
		StatusLine struct {
			Command string
			Padding int
		}
		VimInsertModeRemaps map[string]string
	}
	must(t, json.Unmarshal(current, &applied))
	if applied.StatusLine.Command != shellClaudePath(p.result.Renderer) || applied.StatusLine.Padding != 9 ||
		applied.VimInsertModeRemaps["kk"] != "<Esc>" || applied.VimInsertModeRemaps["jj"] != "<Esc>" {
		t.Fatalf("retry replaced unrelated values: %s", current)
	}
	for _, key := range []string{"hooks", "permissions", "mcpServers", "subagentStatusLine"} {
		if !strings.Contains(string(current), `"`+key+`"`) {
			t.Fatalf("retry removed %s", key)
		}
	}
	finished, err := plan(c)
	must(t, err)
	if finished.changed() {
		t.Fatal("successful retry did not converge")
	}
	for name, invalid := range map[string]string{
		"unmanaged command": `{"statusLine":{"type":"command","command":"custom"}}`,
		"lookalike callback": fmt.Sprintf(`{"statusLine":{"type":"command","command":%q}}`,
			shellClaudePath(legacy)+" provider claude-statusline; echo extra"),
		"invalid JSON": "{",
	} {
		t.Run(name, func(t *testing.T) {
			put(t, statusPath, invalid)
			if _, err := plan(c); err == nil {
				t.Fatalf("accepted malformed or unapproved settings %q", invalid)
			}
			data, err := os.ReadFile(statusPath)
			must(t, err)
			if string(data) != invalid {
				t.Fatal("conflicting settings changed")
			}
		})
	}
	put(t, statusPath, string(current))
	must(t, os.Chmod(profile, 0500))
	defer func() { must(t, os.Chmod(profile, 0700)) }()
	must(t, os.Remove(p.result.Renderer))
	if _, err := plan(c); err == nil {
		t.Fatal("accepted a read-only profile requiring a renderer")
	}
	must(t, os.Chmod(profile, 0700))
	must(t, os.Symlink(legacy, p.result.Renderer))
	if _, err := plan(c); err == nil {
		t.Fatal("accepted a renderer symlink")
	}
	must(t, os.Remove(statusPath))
	must(t, os.Symlink(legacy, statusPath))
	if _, err := plan(c); err == nil {
		t.Fatal("accepted a settings symlink")
	}
}

func TestClaudeOutportDoesNotInferLegacyInstallationFromFilename(t *testing.T) {
	c := fixtureConfig(t)
	home := temp(t)
	t.Setenv("HOME", home)
	lookalike := filepath.Join(home, ".local", "bin", "harness")
	put(t, lookalike, "#!/bin/sh\nexit 97\n")
	must(t, os.Chmod(lookalike, 0700))
	root := filepath.Join(home, ".claude")
	command := shellClaudePath(lookalike) + " provider claude-statusline"
	settings, err := json.Marshal(map[string]any{
		"statusLine": map[string]string{"type": "command", "command": command},
	})
	must(t, err)
	put(t, filepath.Join(root, "settings.json"), string(settings))

	inferred, err := chooseClaudeProfile(c, root, "")
	must(t, err)
	if inferred.Legacy != "" {
		t.Fatalf("inferred ownership of the callback from its filename: %s", inferred.Legacy)
	}
	explicit, err := chooseClaudeProfile(c, root, lookalike)
	must(t, err)
	if explicit.Legacy != command {
		t.Fatalf("explicitly selected callback rejected: %s", explicit.Legacy)
	}
}

func TestClaudeOutportRejectsRendererDirectoryWritableByOthers(t *testing.T) {
	c := fixtureConfig(t)
	profile := filepath.Join(temp(t), "profile")
	s := claudeSelection{Profile: profile}
	data := []byte("synthetic renderer")
	r := claudeRenderer{data: data, digest: fmt.Sprintf("%x", sha256.Sum256(data))}
	shared := filepath.Join(profile, "harness")
	must(t, os.MkdirAll(shared, 0700))
	must(t, os.Chmod(shared, 0777))
	p, err := calculateClaudeOutport(c, s, r, map[string]json.RawMessage{})
	if err == nil || p.result.Result == "UP_TO_DATE" {
		t.Fatalf("accepted an executable directory that other users can write: %v", err)
	}
	if exists(filepath.Join(profile, "settings.json")) || exists(p.result.Renderer) {
		t.Fatal("unsafe directory changed during planning")
	}
}
