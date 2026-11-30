package core

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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

	t.Run("local declarations", func(t *testing.T) {
		// GIVEN a bound workspace with a local declaration and no active runtime.
		c := configure(t)
		must(t, bindState(c))
		fixtureTree(t, c.workspace)

		// WHEN the local graph is requested.
		out, err := run("config", "graph", "--format", "json")

		// THEN only the local declaration is returned.
		if err != nil {
			t.Fatalf("local graph: %v\n%s", err, out)
		}
		var local graphView
		must(t, json.Unmarshal(out, &local))
		if local.Scope != "local_desired" || len(local.Nodes) != 1 || local.Nodes[0].ID != "agent/reviewer" {
			t.Fatalf("unexpected local graph: %s", out)
		}
	})

	t.Run("no active runtime", func(t *testing.T) {
		// GIVEN a fresh state directory without an active runtime.
		c := configure(t)

		// WHEN the active graph is requested.
		out, err := run("graph", "--format", "json")

		// THEN the command reports the missing runtime and leaves state untouched.
		if err == nil || !strings.Contains(string(out), "no active runtime") {
			t.Fatalf("expected no active runtime: %v\n%s", err, out)
		}
		if exists(c.runtime) || exists(filepath.Join(c.state, "operation.lock")) {
			t.Fatal("missing-runtime query wrote state")
		}
	})

	t.Run("reads without a key while another operation holds the lock", func(t *testing.T) {
		// GIVEN an active generation with an external skill and an in-progress operation.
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

		// WHEN the runtime graph is queried for consumers of the external skill.
		out, err := run(
			"graph", "skill/imported", "--format", "json", "--reverse", "--relation", "hints", "--depth", "1",
		)

		// THEN the graph keeps the external origin and edge direction, and leaves state untouched.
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
			// GIVEN an active generation with an incompatible graph.
			c := configure(t)
			generation := filepath.Join(c.runtime, "generation-fixture")
			put(t, filepath.Join(generation, ".capability-graph.json"), tc.manifest)
			must(t, os.Symlink(generation, filepath.Join(c.runtime, "skills")))

			// WHEN the active graph is requested.
			out, err := run("graph", "--format", "json")

			// THEN the command rejects the graph with the expected diagnostic.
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
	out, err = setupInTerminal(binary, "empty\nclaude kiro\n", "y\n")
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
	out, err = setupInTerminal(binary, "\n", "")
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

func setupInTerminal(binary string, input, confirm string) ([]byte, error) {
	const script = `
import errno, os, pty, subprocess, sys
master, slave = pty.openpty()
command = subprocess.Popen([sys.argv[1], "setup"], stdin=slave, stdout=slave, stderr=slave)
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
	return exec.CommandContext(ctx, "python3", "-c", script, binary, input, confirm).CombinedOutput()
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
