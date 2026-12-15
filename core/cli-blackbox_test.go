package core

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
)

func TestCoreCLIScenario(t *testing.T) {
	if testing.Short() {
		t.Skip("scenario test")
	}
	binary := coreScenarioBinary(t)
	testscript.Run(t, testscript.Params{
		Files:               []string{"scenario-status.txtar"},
		RequireExplicitExec: true,
		RequireUniqueNames:  true,
		Setup: func(env *testscript.Env) error {
			env.Setenv("HARNESS_BIN", binary)
			env.Setenv("HARNESS_REPO", filepath.Join(env.WorkDir, "repo"))
			env.Setenv("HARNESS_STATE", filepath.Join(env.WorkDir, "state"))
			env.Setenv("HARNESS_VAULT", filepath.Join(env.WorkDir, "vault", "capability.enc"))
			env.Setenv("HARNESS_AGE_KEY", filepath.Join(env.WorkDir, "config", "age.key"))
			env.Setenv("HOME", filepath.Join(env.WorkDir, "home"))
			return nil
		},
	})
}

func coreScenarioBinary(t *testing.T) string {
	t.Helper()
	if binary := os.Getenv("HARNESS_CORE_BIN"); binary != "" {
		path, err := filepath.Abs(binary)
		must(t, err)
		return path
	}
	binary := filepath.Join(t.TempDir(), "harness")
	cmd := exec.Command("go", "build", "-mod=readonly", "-o", binary, "..")
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build scenario binary: %v\n%s", err, out)
	}
	return binary
}

func TestRuntimeGraphCLI(t *testing.T) {
	integrationOnly(t)
	binary := coreScenarioBinary(t)

	configure := func(t *testing.T) config {
		t.Helper()
		c := fixtureConfig(t)
		t.Setenv("HARNESS_REPO", c.repo)
		t.Setenv("HARNESS_STATE", c.state)
		t.Setenv("HARNESS_VAULT", c.archive)
		t.Setenv("HARNESS_AGE_KEY", c.key)
		return c
	}
	run := func(args ...string) ([]byte, error) {
		return exec.Command(binary, args...).CombinedOutput()
	}

	t.Run("no active runtime", func(t *testing.T) {
		// 활성 런타임이 없는 새 상태 디렉터리를 준비한다.
		c := configure(t)

		// 활성 그래프를 요청한다.
		out, err := run("graph", "--format", "json")

		// 런타임이 없음을 보고하고 상태를 보존한다.
		if err == nil || !strings.Contains(string(out), "no active runtime") {
			t.Fatalf("expected no active runtime: %v\n%s", err, out)
		}
		if exists(c.runtime) || exists(filepath.Join(c.state, "operation.lock")) {
			t.Fatal("missing-runtime query wrote state")
		}
	})

	t.Run("reads without a key while another operation holds the lock", func(t *testing.T) {
		// 외부 스킬을 포함한 활성 세대와 진행 중인 작업을 준비한다.
		c := configure(t)
		must(t, privateDir(c.runtime))
		root := c.workspace
		fixtureTree(t, root)
		put(t, filepath.Join(root, "skill/imported/SKILL.md"), "external skill fixture")
		nodes := map[string]node{
			"reviewer": {Kind: "agent", Hints: []string{"imported"}},
			"imported": {Kind: "skill", Origin: "external"},
		}
		bundle := filepath.Join(c.state, "bundle")
		must(t, runtimeBuild(c, root, bundle, nodes))
		must(t, runtimeActivate(c, bundle))
		must(t, os.Remove(c.key))
		lock, err := operationLock(c)
		must(t, err)
		t.Cleanup(func() { must(t, lock.Close()) })
		stage := filepath.Join(c.state, "stage-marker")
		put(t, stage, "in-progress fixture")

		// 런타임 그래프에서 외부 스킬을 참조하는 항목을 조회한다.
		out, err := run(
			"graph", "skill/imported", "--format", "json", "--reverse", "--relation", "hints", "--depth", "1",
		)

		// 그래프에 외부 출처와 관계 방향을 유지하고 상태를 보존한다.
		if err != nil {
			t.Fatalf("runtime graph: %v\n%s", err, out)
		}
		var graph struct {
			Scope string
			Nodes []struct{ ID, Origin string }
			Edges []graphEdge
		}
		must(t, json.Unmarshal(out, &graph))
		if graph.Scope != "active_runtime" || len(graph.Nodes) != 2 || len(graph.Edges) != 1 {
			t.Fatalf("unexpected runtime graph: %s", out)
		}
		if graph.Nodes[0].ID != "skill/imported" || graph.Nodes[0].Origin != "external" {
			t.Fatalf("external node missing from runtime graph: %s", out)
		}
		if graph.Edges[0].From != "agent/reviewer" || graph.Edges[0].To != "skill/imported" {
			t.Fatalf("reverse query changed the edge direction: %s", out)
		}
		if !exists(stage) || exists(c.archive) || exists(filepath.Join(c.state, "binding")) {
			t.Fatal("runtime query changed local state")
		}
	})

	for _, tc := range []struct{ name, manifest, want string }{
		{
			name: "unsupported schema",
			manifest: `{"schema_version":42,"scope":"bundle",` +
				`"capabilities":{"reviewer":{"kind":"agent"}}}`,
			want: "unsupported runtime graph",
		},
		{
			name: "missing relationship target",
			manifest: `{"schema_version":3,"scope":"bundle",` +
				`"capabilities":{"reviewer":{"kind":"agent","hints":["gone"]}}}`,
			want: "invalid runtime graph",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 호환되지 않는 그래프를 가진 활성 세대를 준비한다.
			c := configure(t)
			generation := filepath.Join(c.runtime, "generation-fixture")
			put(t, filepath.Join(generation, ".capability-graph.json"), tc.manifest)
			must(t, os.Symlink(generation, filepath.Join(c.runtime, "skills")))

			// 활성 그래프를 요청한다.
			out, err := run("graph", "--format", "json")

			// 그래프를 거부하며 예상한 진단을 표시한다.
			if err == nil || !strings.Contains(string(out), tc.want) {
				t.Fatalf("expected %q: %v\n%s", tc.want, err, out)
			}
		})
	}
}

func TestInteractiveSetupApprovesDefaultApply(t *testing.T) {
	integrationOnly(t)
	binary := coreScenarioBinary(t)
	c := fixtureConfig(t)
	t.Setenv("HOME", temp(t))
	t.Setenv("HARNESS_REPO", c.repo)
	t.Setenv("HARNESS_STATE", c.state)
	t.Setenv("HARNESS_VAULT", c.archive)
	c.key = filepath.Join(os.Getenv("HOME"), "test-keys", "age.key")
	t.Setenv("HARNESS_AGE_KEY", c.key)

	out, err := setupInTerminal(binary, "empty\nunknown\n", "")
	if err == nil || !strings.Contains(string(out), "unknown provider") || exists(c.workspace) {
		t.Fatalf("invalid provider did not stop setup: %v\n%s", err, out)
	}
	out, err = setupInTerminal(binary, "empty\nclaude kiro\n", "n\n")
	must(t, err)
	if exists(c.workspace) || exists(providerMarker(c, "claude")) || exists(c.key) {
		t.Fatalf("cancelled setup changed state: %s", out)
	}
	out, err = setupInTerminal(binary, "empty\nclaude kiro\n", "y\n\n")
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if !exists(c.workspace) || exists(c.archive) || exists(c.runtime) {
		t.Fatalf("setup did not prepare only the workspace: %s", out)
	}
	for _, name := range []string{"claude", "kiro"} {
		approved, err := providerApproved(c, name)
		must(t, err)
		path, err := providerLink(c, name)
		must(t, err)
		if !approved || exists(path) {
			t.Fatalf("%s approval or link was wrong after setup: %s", name, out)
		}
	}
	if exists(providerMarker(c, "codex")) || !strings.Contains(string(out), "Next: harness apply") {
		t.Fatalf("setup approved an unselected provider or omitted apply: %s", out)
	}
	out, err = setupInTerminal(binary, "\n", "\n")
	if err != nil || !strings.Contains(string(out), "Already approved: claude kiro") {
		t.Fatalf("reopened setup did not reuse approvals: %v\n%s", err, out)
	}
	put(t, filepath.Join(c.workspace, "skill/example/SKILL.md"),
		"---\nname: example\ndescription: Synthetic fixture.\n---\n\nFixture.\n\n"+
			"```json composition\n{\"requires\":[],\"hints\":[]}\n```\n")
	out, err = exec.Command(binary, "apply").CombinedOutput()
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	for _, name := range []string{"claude", "kiro"} {
		state, err := providerState(c, name)
		must(t, err)
		if state != providerConnected {
			t.Fatalf("%s state = %s after default apply", name, state)
		}
	}
}

func setupInTerminal(binary string, input, confirm string, flags ...string) ([]byte, error) {
	const script = `
import errno, os, pty, subprocess, sys
master, slave = pty.openpty()
command = subprocess.Popen([sys.argv[1], "setup", *sys.argv[4:]], stdin=slave, stdout=slave, stderr=slave)
os.close(slave)
os.write(master, (sys.argv[2] + sys.argv[3]).encode())
while True:
    try:
        chunk = os.read(master, 4096)
    except OSError as error:
        if error.errno != errno.EIO:
            raise
        break
    if not chunk:
        break
    sys.stdout.buffer.write(chunk)
os.close(master)
sys.exit(command.wait())
`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	args := append([]string{"-c", script, binary, input, confirm}, flags...)
	return exec.CommandContext(ctx, "python3", args...).CombinedOutput()
}

func TestApplyProviderDiagnosticsAndSkip(t *testing.T) {
	integrationOnly(t)
	binary := coreScenarioBinary(t)
	c := fixtureConfig(t)
	t.Setenv("HOME", temp(t))
	t.Setenv("HARNESS_REPO", c.repo)
	t.Setenv("HARNESS_STATE", c.state)
	t.Setenv("HARNESS_VAULT", c.archive)
	t.Setenv("HARNESS_AGE_KEY", filepath.Join(os.Getenv("HOME"), "test-keys", "age.key"))
	run := func(want int, args ...string) string {
		t.Helper()
		out, err := exec.Command(binary, args...).CombinedOutput()
		got := 0
		if err != nil {
			failure, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatal(err)
			}
			got = failure.ExitCode()
		}
		if got != want {
			t.Fatalf("%v exit = %d, want %d: %s", args, got, want, out)
		}
		return string(out)
	}

	run(0, "setup", "empty")
	path, err := providerLink(c, "kiro")
	must(t, err)
	must(t, os.MkdirAll(path, 0700))
	for _, id := range []string{"alpha", "beta"} {
		put(t, filepath.Join(c.workspace, "skill", id, "SKILL.md"),
			"---\nname: "+id+"\ndescription: Synthetic fixture.\n---\n\nFixture.\n\n"+
				"```json composition\n{\"requires\":[],\"hints\":[]}\n```\n")
		must(t, os.Symlink(filepath.Join(c.state, "synthetic-dead-target"), filepath.Join(path, id)))
	}
	output := run(0, "apply", "--dry-run", "--verbose", "--format", "json")
	if !strings.Contains(output, `"provider_checks"`) || !strings.Contains(output, ".kiro/skills/alpha") {
		t.Fatalf("preview omitted unapproved provider conflict: %s", output)
	}
	put(t, providerMarker(c, "kiro"), "approved\n")
	for _, flags := range [][]string{nil, {"--dry-run"}} {
		args := append([]string{"apply", "--format", "json"}, flags...)
		out, err := exec.Command(binary, args...).Output()
		if failure, ok := err.(*exec.ExitError); !ok || failure.ExitCode() != 1 {
			t.Fatalf("expected blocked apply, got %v", err)
		}
		var report struct {
			Checks []providerCheck `json:"provider_checks"`
		}
		must(t, json.Unmarshal(out, &report))
		if !slices.ContainsFunc(report.Checks, func(row providerCheck) bool {
			return row.Name == "kiro" && row.Result == "CONFLICT" && row.Approved
		}) {
			t.Fatalf("blocked JSON omitted the approved provider conflict: %s", out)
		}
	}
	output = run(1, "apply")
	for _, want := range []string{".kiro/skills/alpha", ".kiro/skills/beta", "dangling", "vault"} {
		if !strings.Contains(output, want) {
			t.Fatalf("missing %s in diagnostics: %s", want, output)
		}
	}
	if exists(c.archive) || exists(c.runtime) || !exists(c.workspace) {
		t.Fatal("provider preflight changed the deployment state")
	}
	output = run(0, "apply", "--skip-provider", "kiro")
	if !strings.Contains(output, "SKIPPED") || !exists(providerMarker(c, "kiro")) || !exists(c.archive) {
		t.Fatalf("apply did not defer only the selected provider: %s", output)
	}
	for _, id := range []string{"alpha", "beta"} {
		must(t, os.Rename(filepath.Join(path, id), filepath.Join(c.state, "preserved-"+id)))
	}
	run(0, "apply")
	output = run(1, "apply", "--skip-provider", "kiro")
	if !strings.Contains(output, "provider disconnect kiro") || !providerOwned(c, filepath.Join(path, "alpha")) {
		t.Fatalf("skip did not reject connected provider safely: %s", output)
	}
}

func TestApplyAndProviderStatusReportIntegration(t *testing.T) {
	integrationOnly(t)
	binary := coreScenarioBinary(t)
	c := fixtureConfig(t)
	home := temp(t)
	t.Setenv("HOME", home)
	t.Setenv("HARNESS_REPO", c.repo)
	t.Setenv("HARNESS_STATE", c.state)
	t.Setenv("HARNESS_VAULT", c.archive)
	t.Setenv("HARNESS_AGE_KEY", filepath.Join(home, "test-keys", "age.key"))
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(binary, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	skill := func(id, body string) {
		t.Helper()
		put(t, filepath.Join(c.workspace, "skill", id, "SKILL.md"),
			"---\nname: "+id+"\ndescription: Synthetic fixture.\n---\n\n"+body+"\n\n"+
				"```json composition\n{\"requires\":[],\"hints\":[]}\n```\n")
	}

	// 스킬 두 개를 배포한 Vault에서 두 스킬을 모두 수정한다.
	run("setup", "empty")
	skill("alpha", "Fixture.")
	skill("beta", "Fixture.")
	run("apply", "--skip-provider", "claude", "--skip-provider", "codex", "--skip-provider", "kiro")
	if !exists(c.workspace) {
		run("edit", "--path")
	}
	skill("alpha", "Changed fixture.")
	skill("beta", "Changed fixture.")
	archive, err := readRegular(c.archive)
	must(t, err)
	live, err := livePath(c)
	must(t, err)

	// 플래그 없는 미리보기와 기존 --verbose 미리보기를 실행한다.
	for _, flags := range [][]string{nil, {"--verbose"}} {
		output := run(append([]string{"apply", "--dry-run"}, flags...)...)

		// 두 ID를 동작과 함께 표시하고 Vault와 활성 Runtime을 그대로 둔다.
		named := strings.Contains(output, "modified alpha\n") && strings.Contains(output, "modified beta\n")
		if !strings.HasPrefix(output, "PLANNED ") || !named {
			t.Fatalf("preview %v did not name both changes: %s", flags, output)
		}
	}
	var preview struct {
		SchemaVersion int            `json:"schema_version"`
		Details       []changeDetail `json:"details"`
	}
	must(t, json.Unmarshal([]byte(run("apply", "--dry-run", "--format", "json")), &preview))
	if preview.SchemaVersion != 1 || len(preview.Details) != 2 || preview.Details[0].ID != "alpha" {
		t.Fatalf("JSON preview did not name both changes: %+v", preview)
	}
	archiveAfter, err := readRegular(c.archive)
	must(t, err)
	liveAfter, err := livePath(c)
	must(t, err)
	if string(archive) != string(archiveAfter) || live != liveAfter {
		t.Fatal("preview changed the vault or the active runtime")
	}

	// 실제 apply도 배포한 ID를 기록으로 남긴다.
	output := run("apply", "--skip-provider", "claude", "--skip-provider", "codex", "--skip-provider", "kiro")
	deployed := strings.Contains(output, "modified alpha\n") && strings.Contains(output, "modified beta\n")
	if !strings.HasPrefix(output, "APPLIED ") || !deployed {
		t.Fatalf("apply did not name the deployed changes: %s", output)
	}

	// 연결한 Provider에 비관리 디렉터리와 끊어진 비관리 링크를 추가한다.
	run("provider", "connect", "kiro")
	link, err := providerLink(c, "kiro")
	must(t, err)
	put(t, filepath.Join(link, "external", "SKILL.md"), "keep")
	gone := filepath.Join(home, "synthetic-removed-target")
	must(t, os.Symlink(gone, filepath.Join(link, "orphan")))
	before := providerTreeSnapshot(t, home)
	generation, err := livePath(c)
	must(t, err)

	// 기본 상태와 상세 상태를 조회한다.
	brief := run("provider", "status", "kiro")
	verbose := run("provider", "status", "kiro", "--verbose")

	// 기본 출력은 그대로이고 상세 출력은 세대, 건수, 끊어진 항목을 표시한다.
	if brief != "provider=kiro status=CONNECTED\n" {
		t.Fatalf("default provider status changed: %s", brief)
	}
	for _, want := range []string{
		"runtime generation=" + filepath.Base(generation) + " capabilities=2\n",
		"provider=kiro status=CONNECTED managed=2 unmanaged=2 dangling=1\n",
		`dangling provider=kiro entry="orphan" target="` + gone + `"` + "\n",
	} {
		if !strings.Contains(verbose, want) {
			t.Fatalf("missing %q in verbose provider status: %s", want, verbose)
		}
	}
	var inventory ProviderInventoryReport
	must(t, json.Unmarshal([]byte(run("provider", "status", "kiro", "--verbose", "--format", "json")), &inventory))
	reported := inventory.SchemaVersion == 1 && len(inventory.Providers) == 1 &&
		inventory.Providers[0].Links.Dangling == 1 && inventory.Runtime.Capabilities == 2
	if !reported {
		t.Fatalf("unexpected JSON inventory: %+v", inventory)
	}
	if !slices.Equal(before, providerTreeSnapshot(t, home)) {
		t.Fatal("provider status changed the provider directory")
	}
}
