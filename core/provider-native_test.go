package core

import (
	"bytes"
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

	out, err := setupInTerminal(binary, "empty\n\n", "")
	must(t, err)
	if strings.Contains(string(out), "Manage these keys?") || exists(filepath.Join(c.state, nativeApprovalFile)) {
		t.Fatalf("setup still requested native settings approval: %s", out)
	}

	put(t, filepath.Join(c.workspace, "skill/example/SKILL.md"),
		"---\nname: example\ndescription: Synthetic fixture.\n---\n\nFixture.\n\n"+
			"```json composition\n{\"requires\":[],\"hints\":[]}\n```\n")
	type applyReport struct {
		Outcome         string
		SourceChanged   bool                     `json:"source_changed"`
		RuntimeChanged  bool                     `json:"runtime_changed"`
		ProviderChanged bool                     `json:"providers_changed"`
		Phases          *deploymentProgress      `json:"phase_results"`
		Settings        []providerSettingsResult `json:"provider_settings"`
		ConflictCount   int                      `json:"skipped_conflict_count"`
	}
	var report applyReport
	apply := func(args ...string) (map[string]string, error) {
		t.Helper()
		cmd := exec.Command(binary, append([]string{"apply", "--format", "json"}, args...)...)
		var stdout strings.Builder
		cmd.Stdout = &stdout
		runErr := cmd.Run()
		report = applyReport{}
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
	const hud = `{"type":"command", "command":"synthetic-hud", "padding":2}`
	put(t, files["claude/settings.json"], `{"statusLine":`+hud+`,"unmanaged":1}`)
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
	if exists(providerMarker(c, "codex")) || exists(filepath.Join(c.state, nativeApprovalFile)) {
		t.Fatal("native settings apply created a skills approval or needed a stored settings approval")
	}
	claudeSettings, err := os.ReadFile(files["claude/settings.json"])
	must(t, err)
	var claudeValues struct{ EditorMode string }
	must(t, json.Unmarshal(claudeSettings, &claudeValues))
	if !bytes.Contains(claudeSettings, []byte(hud)) || claudeValues.EditorMode != "vim" {
		t.Fatalf("Claude HUD did not coexist with the managed settings: %s", claudeSettings)
	}
	for _, row := range report.Settings {
		if row.Name == "claude" && row.Kind == "settings" && strings.Join(row.PreservedKeys, ",") != "statusLine" {
			t.Fatalf("missing Claude status preservation report: %#v", row)
		}
	}

	project := temp(t)
	firstMCP, err := apply("--claude-project", project)
	must(t, err)
	if firstMCP["claude/.mcp.json"] != "APPLIED" || exists(filepath.Join(c.state, nativeApprovalFile)) {
		t.Fatalf("a directly selected project did not apply without setup: %v", firstMCP)
	}
	setupProject := exec.Command(binary, "setup", "--claude-project", project)
	if out, err = setupProject.CombinedOutput(); err != nil {
		t.Fatalf("could not remember a project without prompts: %v\n%s", err, out)
	}
	mcpFiles := map[string]string{
		"claude/.mcp.json":  filepath.Join(project, ".mcp.json"),
		"codex/config.toml": files["codex/config.toml"],
		"kiro/mcp.json":     filepath.Join(home, ".kiro/settings/mcp.json"),
	}
	kiroMCP, kiroSettings := mcpFiles["kiro/mcp.json"], files["kiro/cli.json"]
	root, marker, _ := nativePaths(kiroMCP, false)
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		must(t, err)
		return data
	}
	appliedMCP := read(kiroMCP)
	const existing = `{"mcpServers":{"context7":{"command":"fixture-mcp","args":["synthetic-private-arg"]}}}`
	const malformed = `{"mcpServers":{"atlassian":{"command":"fixture-mcp"},"context7":{"url":false}}}`
	ciphertext := read(c.archive)
	liveBefore, err := livePath(c)
	must(t, err)
	must(t, os.Remove(kiroSettings))
	put(t, kiroMCP, malformed)
	invalid, err := apply()
	liveAfter, liveErr := livePath(c)
	must(t, liveErr)
	if err == nil || report.Outcome != "BLOCKED" || report.ConflictCount != 0 ||
		invalid["kiro/mcp.json"] != "BLOCKED" || invalid["kiro/cli.json"] != "DEFERRED" ||
		exists(kiroSettings) || liveBefore != liveAfter || !bytes.Equal(ciphertext, read(c.archive)) {
		t.Fatalf("malformed MCP entry did not block before writes: %#v, %v", report, err)
	}
	put(t, kiroMCP, existing)
	approvalPath := filepath.Join(c.state, nativeApprovalFile)
	var oldRecords []nativeApproval
	must(t, json.Unmarshal(read(approvalPath), &oldRecords))
	oldRecords = append(oldRecords, nativeApproval{
		Name: "kiro", Kind: "settings", Path: kiroSettings, Settings: hashBytes([]byte("old scope")),
	})
	must(t, writeNativeApprovals(c, oldRecords))
	const tuiKey = `"chat.statusLine.tui": {`
	withDate := strings.Replace(string(catalog), tuiKey, tuiKey+` "date": true,`, 1)
	put(t, filepath.Join(c.repo, "provider/provider-catalog.json"), withDate)
	preserved := map[string][]byte{kiroMCP: read(kiroMCP), marker: read(marker), approvalPath: read(approvalPath)}
	checkPreserved := func() {
		t.Helper()
		for path, before := range preserved {
			if !bytes.Equal(before, read(path)) {
				t.Fatalf("rewrote preserved file %s", path)
			}
		}
		backups, err := filepath.Glob(filepath.Join(root, ".mcp.json.harness-backup-*"))
		must(t, err)
		if len(backups) != 0 {
			t.Fatalf("backed up a preserved file: %v", backups)
		}
	}
	put(t, marker, `{"owner":"foreign fixture"}`)
	unsafe, err := apply()
	if err == nil || report.Outcome != "BLOCKED" || report.ConflictCount != 0 ||
		unsafe["kiro/mcp.json"] != "BLOCKED" || exists(kiroSettings) {
		t.Fatalf("foreign MCP ownership did not block preflight: %#v", report)
	}
	put(t, marker, string(preserved[marker]))
	t.Setenv("VISUAL", "true")
	editOutput, err := exec.Command(binary, "edit", "skill/example", "--apply").CombinedOutput()
	if err == nil || !strings.Contains(string(editOutput), "BLOCKED") || !exists(c.workspace) {
		t.Fatalf("edit --apply did not retain the workspace: %v, %s", err, editOutput)
	}
	preview, err = apply("--dry-run")
	must(t, err)
	if report.Outcome != "PLANNED" || report.ConflictCount != 1 || preview["kiro/mcp.json"] != "SKIPPED_CONFLICT" ||
		preview["kiro/cli.json"] != "PLANNED" || exists(kiroSettings) {
		t.Fatalf("unexpected conflict preview: %#v", report)
	}
	checkPreserved()
	textPreview, err := exec.Command(binary, "apply", "--dry-run").CombinedOutput()
	must(t, err)
	firstLine, _, _ := strings.Cut(string(textPreview), "\n")
	if !strings.Contains(firstLine, "skipped_conflict_count=1") ||
		!strings.Contains(string(textPreview), "mcpServers.context7") ||
		strings.Contains(string(textPreview), "synthetic-private-arg") {
		t.Fatalf("unexpected conflict diagnostics: %s", textPreview)
	}
	skipped, err := apply()
	must(t, err)
	if report.Outcome != "APPLIED" || report.ConflictCount != 1 || skipped["kiro/cli.json"] != "APPLIED" ||
		skipped["kiro/mcp.json"] != "SKIPPED_CONFLICT" || !exists(kiroSettings) {
		t.Fatalf("default apply did not continue after preserving the MCP file: %#v", report)
	}
	var kiroValues map[string]map[string]bool
	must(t, json.Unmarshal(read(kiroSettings), &kiroValues))
	if !kiroValues["chat.statusLine.tui"]["date"] {
		t.Fatalf("changed Kiro declaration was not applied with the old scope record: %s", read(kiroSettings))
	}
	for _, row := range report.Settings {
		if row.Path == kiroMCP && (row.ConflictCode != "MCP_ENTRY_CONFLICT" ||
			strings.Join(row.ConflictKeys, ",") != "mcpServers.context7" ||
			row.Written || row.Backup != "" || len(row.Keys) != 0) {
			t.Fatalf("incorrect JSON details for the preserved MCP file: %#v", row)
		}
	}
	checkPreserved()
	repeated, err = apply()
	must(t, err)
	if report.Outcome != "UP_TO_DATE" || report.ConflictCount != 1 || repeated["kiro/mcp.json"] != "SKIPPED_CONFLICT" {
		t.Fatalf("retry lost the conflict: %#v", report)
	}
	put(t, kiroMCP, string(appliedMCP))

	replacement := "https://reviewed.example/mcp"
	updated := strings.Replace(withDate, "https://mcp.atlassian.com/v2/mcp", replacement, 1)
	put(t, filepath.Join(c.repo, "provider/provider-catalog.json"), updated)
	changedMCP, err := apply()
	if err != nil {
		t.Fatalf("changed owned endpoints did not apply directly: %v, %v", err, changedMCP)
	}
	for target, path := range mcpFiles {
		data, err := os.ReadFile(path)
		must(t, err)
		if changedMCP[target] != "APPLIED" || !strings.Contains(string(data), replacement) {
			t.Fatalf("changed endpoint missing for %s: %s %v", target, data, changedMCP)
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
	converged, err := apply()
	must(t, err)
	require(converged, "UP_TO_DATE")
	for _, path := range mcpFiles {
		data, err := os.ReadFile(path)
		must(t, err)
		if !strings.Contains(string(data), replacement) {
			t.Fatal("removing a declaration deleted existing provider configuration")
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
	plans, err := planNativeSettings(c, nil, false, "")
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
	retry, err := planNativeSettings(c, nil, false, "")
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
	plans, err := planNativeSettings(c, nil, false, "")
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
	plans, err := planNativeSettings(c, nil, false, "")
	must(t, err)
	_, marker, _ := nativePaths(target.Path, false)
	must(t, plans[0].prepareOwnership(marker, nil))
	put(t, target.Path, "original\napproved\n")
	recovered, err := planNativeSettings(c, nil, false, "")
	must(t, err)
	if recovered[0].result.Result != "UP_TO_DATE" || !recovered[0].owner.pendingApplied(recovered[0].before) {
		t.Fatal("the verified candidate did not recover its ownership record")
	}
	for _, edit := range []string{"unrelated user edit\napproved\n", "unrelated user edit\n"} {
		put(t, target.Path, edit)
		ambiguous, err := planNativeSettings(c, nil, false, "")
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
	plans, err := planNativeSettings(c, nil, false, "")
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

func TestApplyPlansSettingsWithOutdatedLegacyClaudeScope(t *testing.T) {
	c := fixtureConfig(t)
	target := nativeFixtureTarget(t, temp(t), "settings.json")
	target.LegacyApproval = func([]byte, string) (string, error) { return "", nil }
	c.native = map[string]NativeAdapter{"claude": nativeFixtureAdapter{"claude", []NativeTarget{target}}}
	old, err := json.Marshal(map[string]string{"profile": filepath.Dir(target.Path)})
	must(t, err)
	put(t, filepath.Join(c.state, "claude-settings.json"), string(old))
	plans, err := planNativeSettings(c, nil, false, "")
	must(t, err)
	if len(plans) != 1 || plans[0].result.Result != "PLANNED" {
		t.Fatalf("outdated compatibility record prevented reconciliation: %#v", plans)
	}
}

func TestNativePlanRejectsOverlappingDefaultPaths(t *testing.T) {
	c := fixtureConfig(t)
	target := nativeFixtureTarget(t, temp(t), "settings.json")
	c.native = map[string]NativeAdapter{
		"claude": nativeFixtureAdapter{"claude", []NativeTarget{target}},
		"kiro":   nativeFixtureAdapter{"kiro", []NativeTarget{target}},
	}
	_, err := planNativeSettings(c, nil, false, "")
	if err == nil || !strings.Contains(err.Error(), "overlapping provider settings targets") || exists(target.Path) {
		t.Fatalf("overlapping settings paths did not fail preflight: %v", err)
	}
}

func TestLegacyClaudeRecordDoesNotBlockOtherProviders(t *testing.T) {
	c := fixtureConfig(t)
	c.native = make(map[string]NativeAdapter)
	var claude NativeTarget
	for _, name := range []string{"claude", "codex", "kiro"} {
		target := nativeFixtureTarget(t, temp(t), "settings.json")
		if name == "claude" {
			target.LegacyApproval = func([]byte, string) (string, error) { return "", nil }
			claude = target
		}
		c.native[name] = nativeFixtureAdapter{name, []NativeTarget{target}}
	}
	record := func(profile string) {
		t.Helper()
		old, err := json.Marshal(map[string]string{"profile": profile})
		must(t, err)
		put(t, filepath.Join(c.state, "claude-settings.json"), string(old))
	}
	record(filepath.Dir(claude.Path))
	plans, err := planNativeSettings(c, nil, false, "")
	must(t, err)

	// 계획 뒤 승인 기록이 실제로 바뀌면 어떤 대상도 쓰지 않는다.
	record(temp(t))
	if err = applyNativeSettings(c, plans); err == nil {
		t.Fatal("changed approval record was accepted")
	}
	for _, plan := range plans {
		if exists(plan.approval.Path) {
			t.Fatalf("changed approval record allowed a write: %s", plan.result.Name)
		}
	}

	record(filepath.Dir(claude.Path))
	for _, want := range []string{"APPLIED", "UP_TO_DATE"} {
		plans, err = planNativeSettings(c, nil, false, "")
		must(t, err)
		must(t, applyNativeSettings(c, plans))
		for _, plan := range plans {
			if plan.result.Result != want {
				t.Fatalf("%s = %s, want %s", plan.result.Name, plan.result.Result, want)
			}
		}
	}
}
