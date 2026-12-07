package core

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeSettingsCLI(t *testing.T) {
	integrationOnly(t)
	binary := coreScenarioBinary(t)
	c := fixtureConfig(t)
	home := temp(t)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("KIRO_HOME", filepath.Join(home, ".kiro"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("HARNESS_REPO", c.repo)
	t.Setenv("HARNESS_STATE", c.state)
	t.Setenv("HARNESS_VAULT", c.archive)
	t.Setenv("HARNESS_AGE_KEY", filepath.Join(home, "keys", "age.key"))
	catalog, err := os.ReadFile("../provider/provider-catalog.json")
	must(t, err)
	put(t, filepath.Join(c.repo, "provider/provider-catalog.json"), string(catalog))

	out, err := setupInTerminal(binary, "empty\n\n", "y\ny\nn\ny\nn\n")
	must(t, err)
	for _, provider := range []string{"Claude", "Codex", "Kiro"} {
		if !strings.Contains(string(out), provider+" settings target") {
			t.Fatalf("setup did not surface %s independently: %s", provider, out)
		}
	}

	put(t, filepath.Join(c.workspace, "skill/example/SKILL.md"),
		"---\nname: example\ndescription: Synthetic fixture.\n---\n\nFixture.\n\n"+
			"```json composition\n{\"requires\":[],\"hints\":[]}\n```\n")
	var report struct {
		Outcome         string
		SourceChanged   bool                                  `json:"source_changed"`
		RuntimeChanged  bool                                  `json:"runtime_changed"`
		ProviderChanged bool                                  `json:"providers_changed"`
		Phases          *deploymentProgress                   `json:"phase_results"`
		Settings        []struct{ Name, Result, Path string } `json:"provider_settings"`
	}
	apply := func(args ...string) (map[string]string, error) {
		t.Helper()
		cmd := exec.Command(binary, append([]string{"apply", "--format", "json"}, args...)...)
		var stdout strings.Builder
		cmd.Stdout = &stdout
		runErr := cmd.Run()
		report.Phases = nil
		must(t, json.Unmarshal([]byte(stdout.String()), &report))
		results := make(map[string]string)
		for _, row := range report.Settings {
			if row.Path != "" {
				results[row.Name+"/"+filepath.Base(row.Path)] = row.Result
			}
		}
		return results, runErr
	}
	files := map[string]string{
		"claude/settings.json": filepath.Join(home, ".claude/settings.json"),
		"codex/config.toml":    filepath.Join(home, ".codex/config.toml"),
		"kiro/cli.json":        filepath.Join(home, ".kiro/settings/cli.json"),
	}
	require := func(results map[string]string, expected string) {
		t.Helper()
		for name := range files {
			if results[name] != expected {
				t.Fatalf("%s: want %s, got %v", name, expected, results)
			}
		}
	}
	preview, err := apply("--dry-run")
	must(t, err)
	require(preview, "PLANNED")
	for _, path := range files {
		if exists(filepath.Dir(path)) {
			t.Fatalf("preview created %s", filepath.Dir(path))
		}
	}
	if exists(c.archive) || exists(c.runtime) {
		t.Fatal("preview changed runtime or ciphertext")
	}
	conflict := files["codex/config.toml"]
	external := filepath.Join(temp(t), "managed-by-other-tool")
	put(t, external, "# unmanaged synthetic file\n")
	must(t, os.MkdirAll(filepath.Dir(conflict), 0700))
	must(t, os.Symlink(external, conflict))
	blockedProfiles, err := apply()
	if err == nil || report.Outcome != "BLOCKED" || report.SourceChanged || report.RuntimeChanged ||
		report.ProviderChanged || report.Phases == nil || report.Phases.Vault != "NOT_RUN" ||
		blockedProfiles["claude/settings.json"] != "DEFERRED" || blockedProfiles["codex/config.toml"] != "BLOCKED" ||
		blockedProfiles["kiro/cli.json"] != "DEFERRED" || exists(c.archive) || exists(c.runtime) {
		t.Fatalf("conflict preflight reported wrong effects: %#v, %v", report, err)
	}
	must(t, os.Remove(conflict))
	changed, err := apply()
	must(t, err)
	require(changed, "APPLIED")
	for _, path := range files {
		if !exists(path) {
			t.Fatalf("settings missing: %s", path)
		}
	}
	repeated, err := apply()
	must(t, err)
	require(repeated, "UP_TO_DATE")
	if exists(filepath.Join(home, ".kiro/settings/mcp.json")) || exists(providerMarker(c, "codex")) {
		t.Fatal("settings approval affected unrelated MCP or Skills")
	}
	project := temp(t)
	approveMCP := func() {
		t.Helper()
		out, err := setupInTerminal(binary, "\n", "\ny\n\ny\n\ny\n", "--claude-project", project)
		if err != nil || !strings.Contains(string(out), "Public MCP: atlassian https://") {
			t.Fatalf("MCP approval failed: %v\n%s", err, out)
		}
	}
	approveMCP()
	firstMCP, err := apply()
	must(t, err)
	mcpFiles := map[string]string{
		"claude/.mcp.json":  filepath.Join(project, ".mcp.json"),
		"codex/config.toml": files["codex/config.toml"],
		"kiro/mcp.json":     filepath.Join(home, ".kiro/settings/mcp.json"),
	}
	replacement := "https://reviewed.example/mcp"
	updated := strings.Replace(string(catalog), "https://mcp.atlassian.com/v2/mcp", replacement, 1)
	put(t, filepath.Join(c.repo, "provider/provider-catalog.json"), updated)
	blocked, err := apply()
	if err == nil {
		t.Fatal("catalog endpoint changed without explicit approval")
	}
	for target := range mcpFiles {
		if firstMCP[target] != "APPLIED" || blocked[target] != "BLOCKED" {
			t.Fatalf("MCP settings state for %s: first=%v blocked=%v", target, firstMCP, blocked)
		}
	}
	approveMCP()
	changedMCP, err := apply()
	if err != nil {
		t.Fatalf("reapproved owned endpoints did not apply: %v, %v", err, changedMCP)
	}
	for target, path := range mcpFiles {
		data, err := os.ReadFile(path)
		must(t, err)
		if changedMCP[target] != "APPLIED" || !strings.Contains(string(data), replacement) {
			t.Fatalf("reapproved endpoint missing for %s: %s %v", target, data, changedMCP)
		}
	}
	movedProject := project + "-moved"
	must(t, os.Rename(project, movedProject))
	defer os.RemoveAll(movedProject)
	if _, err = apply(); err == nil || exists(project) {
		t.Fatal("apply recreated a Claude project that had moved")
	}
	must(t, os.Rename(movedProject, project))
	var catalogWithoutMCP map[string]json.RawMessage
	must(t, json.Unmarshal([]byte(updated), &catalogWithoutMCP))
	delete(catalogWithoutMCP, "mcp_servers")
	removed, err := json.Marshal(catalogWithoutMCP)
	must(t, err)
	put(t, filepath.Join(c.repo, "provider/provider-catalog.json"), string(removed))
	out, err = setupInTerminal(binary, "\n", "\ndisable\n\ndisable\n\ndisable\n")
	if err != nil || strings.Count(string(out), "Revoke the previous approval?") != 3 {
		t.Fatalf("setup did not offer to revoke the removed scopes: %v\n%s", err, out)
	}
	converged, err := apply()
	must(t, err)
	require(converged, "UP_TO_DATE")
	for _, path := range mcpFiles {
		data, err := os.ReadFile(path)
		must(t, err)
		if !strings.Contains(string(data), replacement) {
			t.Fatal("revoking a scope removed existing provider configuration")
		}
	}
}

type nativeFixtureAdapter struct {
	name    string
	targets []NativeTarget
}

func (f nativeFixtureAdapter) Name() string { return f.name }
func (f nativeFixtureAdapter) Targets(context NativeContext) ([]NativeTarget, error) {
	targets := append([]NativeTarget(nil), f.targets...)
	if f.name == "codex" && len(targets) != 0 {
		var row struct{ URL string }
		if err := json.Unmarshal(context.Catalog, &row); err != nil {
			return nil, err
		}
		if row.URL != "" {
			value, _ := json.Marshal(row.URL)
			targets[0].MCP = map[string]json.RawMessage{"mcp_servers.server.url": value}
		}
	}
	return targets, nil
}

func nativeFixtureTarget(t *testing.T, directory, file string) NativeTarget {
	t.Helper()
	value := []byte("approved fixture\n")
	return NativeTarget{
		Kind: "settings", File: file, Path: filepath.Join(directory, file),
		Settings: map[string]json.RawMessage{"settings.key": json.RawMessage(`true`)},
		Merge: func(change NativeMerge, _ map[string]json.RawMessage) ([]byte, []string, error) {
			if string(change.Before) == string(value) {
				return change.Before, nil, nil
			}
			return value, []string{"settings.key"}, nil
		},
	}
}

func TestSetupRejectsChangedMCPDeclaration(t *testing.T) {
	c := fixtureConfig(t)
	t.Setenv("HOME", temp(t))
	target := nativeFixtureTarget(t, temp(t), "config.toml")
	c.native = map[string]NativeAdapter{"codex": nativeFixtureAdapter{"codex", []NativeTarget{target}}}
	catalog := filepath.Join(c.repo, "provider/provider-catalog.json")
	fixture, err := os.ReadFile(catalog)
	must(t, err)
	changeURL := func(url string) {
		t.Helper()
		put(t, catalog, strings.Replace(string(fixture), "{", `{"url":"`+url+`",`, 1))
	}
	changeURL("https://original.example/mcp")
	first, err := readSetupDetails(c, "")
	must(t, err)
	changeURL("https://changed.example/mcp")
	second, err := readSetupDetails(c, "")
	must(t, err)
	if second.matches(first) {
		t.Fatal("setup approved an MCP endpoint the user did not review")
	}
}

func TestNativeApplyPartialFailureAndRetry(t *testing.T) {
	c := fixtureConfig(t)
	root := temp(t)
	c.native = make(map[string]NativeAdapter)
	var approvals []nativeApproval
	for _, name := range []string{"claude", "codex", "kiro"} {
		target := nativeFixtureTarget(t, filepath.Join(root, name), "settings.json")
		c.native[name] = nativeFixtureAdapter{name, []NativeTarget{target}}
		approvals = append(approvals, nativeApproval{
			Name: name, Kind: target.Kind, Path: target.Path, Settings: nativeScope(target.Settings, false),
		})
	}
	must(t, writeNativeApprovals(c, approvals))
	plans, err := planNativeSettings(c, nil)
	must(t, err)
	changed := filepath.Join(root, "codex", "settings.json")
	put(t, changed, "saved while planning\n")
	if err := applyNativeSettings(c, plans); err == nil {
		t.Fatal("apply accepted a settings change after preflight")
	}
	observed := nativeResults(plans)
	if observed[0].Result != "APPLIED" || observed[1].Result != "INCOMPLETE" ||
		observed[2].Result != "APPLIED" {
		t.Fatalf("partial results lost: %#v", observed)
	}
	actual, err := os.ReadFile(changed)
	must(t, err)
	if string(actual) != "saved while planning\n" {
		t.Fatal("apply overwrote the concurrent edit")
	}
	retry, err := planNativeSettings(c, nil)
	must(t, err)
	must(t, applyNativeSettings(c, retry))
	actual, err = os.ReadFile(retry[1].result.Backup)
	must(t, err)
	if retry[0].result.Result != "UP_TO_DATE" || retry[1].result.Result != "APPLIED" ||
		retry[2].result.Result != "UP_TO_DATE" || string(actual) != "saved while planning\n" {
		t.Fatalf("retry or backup did not converge: %#v", nativeResults(retry))
	}
}

func TestPlanRejectsCandidateAboveNativeSizeLimit(t *testing.T) {
	c := fixtureConfig(t)
	target := nativeFixtureTarget(t, temp(t), "settings.json")
	target.Merge = func(change NativeMerge, _ map[string]json.RawMessage) ([]byte, []string, error) {
		return append(change.Before, '\n'), []string{"settings.key"}, nil
	}
	c.native = map[string]NativeAdapter{"codex": nativeFixtureAdapter{"codex", []NativeTarget{target}}}
	put(t, target.Path, strings.Repeat("a", maxNativeFile))
	must(t, writeNativeApprovals(c, []nativeApproval{
		{Name: "codex", Kind: target.Kind, Path: target.Path, Settings: nativeScope(target.Settings, false)},
	}))
	plans, err := planNativeSettings(c, nil)
	if err == nil || nativeResults(plans)[0].Result != "BLOCKED" {
		t.Fatalf("plan accepted oversized output: %v, %v", nativeResults(plans), err)
	}
}

func TestNativeOwnershipRequiresExplicitIdentity(t *testing.T) {
	marker := filepath.Join(temp(t), ".harness-fixture.owner")
	for _, malformed := range []string{"{}", "null", `{"settings":true}`} {
		put(t, marker, malformed)
		if _, _, err := readNativeOwnership(marker, "expected-owner", nil); err == nil {
			t.Fatalf("ownerless marker accepted: %s", malformed)
		}
	}
}

func TestNativeOwnershipRecoveryRequiresEvidence(t *testing.T) {
	c := fixtureConfig(t)
	target := nativeFixtureTarget(t, temp(t), "settings.json")
	target.Merge = func(change NativeMerge, _ map[string]json.RawMessage) ([]byte, []string, error) {
		if strings.HasSuffix(string(change.Before), "approved\n") {
			return change.Before, nil, nil
		}
		return append(append([]byte(nil), change.Before...), []byte("approved\n")...), []string{"settings.key"}, nil
	}
	c.native = map[string]NativeAdapter{"codex": nativeFixtureAdapter{"codex", []NativeTarget{target}}}
	put(t, target.Path, "original\n")
	must(t, writeNativeApprovals(c, []nativeApproval{
		{Name: "codex", Kind: target.Kind, Path: target.Path, Settings: nativeScope(target.Settings, false)},
	}))
	plans, err := planNativeSettings(c, nil)
	must(t, err)
	_, marker, _ := nativePaths(target.Path, false)
	must(t, plans[0].prepareOwnership(marker, nil))
	put(t, target.Path, "original\napproved\n")
	recovered, err := planNativeSettings(c, nil)
	must(t, err)
	if recovered[0].result.Result != "UP_TO_DATE" || !recovered[0].owner.pendingApplied(recovered[0].before) {
		t.Fatal("the verified candidate did not recover its ownership record")
	}
	for _, edit := range []string{"unrelated user edit\napproved\n", "unrelated user edit\n"} {
		put(t, target.Path, edit)
		ambiguous, err := planNativeSettings(c, nil)
		if err == nil || ambiguous[0].result.Result != "BLOCKED" {
			t.Errorf("plan inferred ownership after an external edit: %v, %v", nativeResults(ambiguous), err)
		}
	}
}

func TestClaudeApplyPreservesLegacyOwnershipForRollback(t *testing.T) {
	c := fixtureConfig(t)
	target := nativeFixtureTarget(t, temp(t), "settings.json")
	target.LegacyApproval = func([]byte, string) (string, error) { return "", nil }
	target.Merge = func(change NativeMerge, _ map[string]json.RawMessage) ([]byte, []string, error) {
		if !change.Owned {
			t.Error("migration lost the proof of legacy ownership")
		}
		return []byte("migrated\n"), []string{"settings.key"}, nil
	}
	c.native = map[string]NativeAdapter{"claude": nativeFixtureAdapter{"claude", []NativeTarget{target}}}
	put(t, target.Path, "legacy settings\n")
	marker := filepath.Join(filepath.Dir(target.Path), ".harness-claude-owner")
	owner := hashBytes([]byte(c.repo+"\n"+c.state+"\n"+c.archive)) + "\n"
	put(t, marker, owner)
	must(t, writeNativeApprovals(c, []nativeApproval{
		{Name: "claude", Kind: target.Kind, Path: target.Path, Settings: nativeScope(target.Settings, false)},
	}))
	plans, err := planNativeSettings(c, nil)
	must(t, err)
	must(t, applyNativeSettings(c, plans))
	result := plans[0].result
	if result.Result != "APPLIED" {
		t.Fatalf("migration result = %s", result.Result)
	}
	previous, err := os.ReadFile(result.Backup)
	must(t, err)
	legacy, err := os.ReadFile(marker)
	must(t, err)
	if string(previous) != "legacy settings\n" || string(legacy) != owner {
		t.Fatal("restoring the settings backup would leave incompatible legacy ownership")
	}
}

func TestSetupCanReplaceOutdatedLegacyClaudeScope(t *testing.T) {
	c := fixtureConfig(t)
	target := nativeFixtureTarget(t, temp(t), "settings.json")
	target.LegacyApproval = func([]byte, string) (string, error) { return "", nil }
	c.native = map[string]NativeAdapter{"claude": nativeFixtureAdapter{"claude", []NativeTarget{target}}}
	old, err := json.Marshal(map[string]string{"profile": filepath.Dir(target.Path)})
	must(t, err)
	put(t, filepath.Join(c.state, "claude-settings.json"), string(old))
	if _, err = planNativeSettings(c, nil); err == nil {
		t.Fatal("legacy approval authorized a new managed key")
	}
	current, err := describeNativeSetup(c, "")
	must(t, err)
	if len(current.targets) != 1 || current.targets[0].CurrentSettings {
		t.Fatalf("setup reported a stale legacy scope as current: %#v", current.targets)
	}
	choice := SetupNativeChoice{Name: "claude", Kind: target.Kind, Scope: "settings", Enable: true}
	rows, err := nextNativeApprovals(c, SetupRequest{Native: []SetupNativeChoice{choice}}, current)
	must(t, err)
	must(t, writeNativeApprovals(c, rows))
	if _, err = planNativeSettings(c, nil); err != nil {
		t.Fatalf("reapproved Claude scope remains blocked: %v", err)
	}
}
