package provider

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"tonys-agent-harness/core"
)

func TestMCPFragmentsRejectInvalidCatalog(t *testing.T) {
	const provider = `{"name":"claude","adapter":"claude-http","fragment_file":"mcp.json",` +
		`"skills_path":".claude/skills"}`
	for _, test := range []struct{ name, servers string }{
		{"unsafe escape", `[{"name":"example","url":"https://example.invalid/a\nb"}]`},
		{"userinfo", `[{"name":"example","url":"https://name@example.invalid/mcp"}]`},
		{"query", `[{"name":"example","url":"https://example.invalid/mcp?q=1"}]`},
		{"extra settings", `[{"name":"example","url":"https://example.invalid","autoApprove":["*"]}]`},
		{"loopback", `[{"name":"example","url":"https://127.0.0.1/mcp"}]`},
		{"local hostname", `[{"name":"example","url":"https://mcp.localhost/mcp"}]`},
		{"encoded control", `[{"name":"example","url":"https://example.invalid/%0a"}]`},
		{"home domain", `[{"name":"example","url":"https://mcp.home.arpa/mcp"}]`},
		{"private IP", `[{"name":"example","url":"https://192.168.0.1/mcp"}]`},
		{"invalid port", `[{"name":"example","url":"https://example.invalid:99999/mcp"}]`},
		{"invalid percent encoding", `[{"name":"example","url":"https://example.invalid/%zz"}]`},
		{"duplicate servers", `[{"name":"example","url":"https://example.invalid/a"},` +
			`{"name":"example","url":"https://example.invalid/b"}]`},
		{"dotted server", `[{"name":"a.b","url":"https://example.invalid/mcp"}]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := `{"mcp_servers":` + test.servers + `,"providers":[` + provider + `]}`
			if _, err := evaluateMCPFragments(t, input); err == nil {
				t.Fatal("unapproved config accepted")
			}
		})
	}
	for _, test := range []struct{ name, entry string }{
		{"duplicate",
			`{"name":"foo","adapter":"codex-toml","fragment_file":"config.toml","skills_path":".codex/skills"}`},
		{"changed built-in format",
			`{"name":"codex","adapter":"claude-http","fragment_file":"mcp.json","skills_path":".codex/skills"}`},
		{"incorrect filename",
			`{"name":"other","adapter":"claude-http","fragment_file":"../bad","skills_path":".other/skills"}`},
		{"unsafe skills",
			`{"name":"other","adapter":"claude-http","fragment_file":"mcp.json","skills_path":".other/../bad"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := `{"mcp_servers":[],"providers":[
{"name":"foo","adapter":"codex-toml","fragment_file":"config.toml","skills_path":".codex/skills"},` + test.entry + `]}`
			if _, err := evaluateMCPFragments(t, input); err == nil {
				t.Fatal("unapproved Provider metadata accepted")
			}
		})
	}
}

func TestMCPFragmentChangeIsLocalAndDeterministic(t *testing.T) {
	catalog, err := os.ReadFile("provider-catalog.json")
	mustProviderTest(t, err)
	before, err := evaluateMCPFragments(t, string(catalog))
	mustProviderTest(t, err)
	again, err := evaluateMCPFragments(t, string(catalog))
	mustProviderTest(t, err)
	if !bytes.Equal(before, again) {
		t.Fatal("fragment output is not deterministic")
	}
	var input struct {
		Servers   []map[string]string `json:"mcp_servers"`
		Providers json.RawMessage     `json:"providers"`
	}
	mustProviderTest(t, json.Unmarshal(catalog, &input))
	const first = "https://public.example.invalid:8443/example%20path"
	const second = "https://public.example.invalid/another"
	for _, server := range input.Servers {
		if server["name"] == "atlassian" {
			server["url"] = first
		}
	}
	left, err := json.Marshal(input)
	mustProviderTest(t, err)
	for _, server := range input.Servers {
		if server["name"] == "atlassian" {
			server["url"] = second
		}
	}
	right, err := json.Marshal(input)
	mustProviderTest(t, err)
	from, err := evaluateMCPFragments(t, string(left))
	mustProviderTest(t, err)
	to, err := evaluateMCPFragments(t, string(right))
	mustProviderTest(t, err)
	expected := bytes.ReplaceAll(from, []byte(first), []byte(second))
	if bytes.Count(from, []byte(first)) != 3 || !bytes.Equal(expected, to) {
		t.Fatal("shared URL change should affect one item in each Provider fragment")
	}
}

func evaluateMCPFragments(t *testing.T, catalog string) ([]byte, error) {
	t.Helper()
	nix, err := exec.LookPath("nix")
	if err != nil {
		t.Skip("Nix is required for Provider artifact tests")
	}
	path := t.TempDir()
	adapter, err := os.ReadFile("adapter-config.nix")
	mustProviderTest(t, err)
	mustProviderTest(t, os.WriteFile(filepath.Join(path, "adapter-config.nix"), adapter, 0600))
	mustProviderTest(t, os.WriteFile(filepath.Join(path, "provider-catalog.json"), []byte(catalog), 0600))
	// 공개 어댑터와 합성 카탈로그만 평가한다.
	return exec.Command(nix, "eval", "--offline", "--json", "--file",
		filepath.Join(path, "adapter-config.nix"), "fragments").Output()
}

func mustProviderTest(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestNativeFragmentsMatchAdapters(t *testing.T) {
	nix, err := exec.LookPath("nix")
	if err != nil {
		t.Skip("Nix is required for Provider artifact tests")
	}
	catalog, err := os.ReadFile("provider-catalog.json")
	mustProviderTest(t, err)
	cmd := exec.Command(nix, "eval", "--offline", "--json", "--file", "adapter-config.nix")
	output, err := cmd.Output()
	if problem, ok := err.(*exec.ExitError); ok {
		t.Fatal(string(problem.Stderr))
	}
	mustProviderTest(t, err)
	var fragments struct {
		Settings     json.RawMessage
		KiroSettings json.RawMessage
		Fragments    map[string]struct{ Value json.RawMessage }
	}
	mustProviderTest(t, json.Unmarshal(output, &fragments))
	for _, adapter := range NativeAdapters() {
		t.Run(adapter.Name(), func(t *testing.T) {
			targets, err := adapter.Targets(core.NativeContext{Catalog: catalog})
			mustProviderTest(t, err)
			for _, target := range targets {
				before, err := selectFragment(adapter.Name(), target.Kind, fragments.Settings,
					fragments.KiroSettings, fragments.Fragments[adapter.Name()].Value)
				mustProviderTest(t, err)
				desired := make(map[string]json.RawMessage)
				maps.Copy(desired, target.Settings)
				maps.Copy(desired, target.MCP)
				after, keys, err := target.Merge(core.NativeMerge{Before: before}, desired)
				mustProviderTest(t, err)
				if len(keys) != 0 || !bytes.Equal(after, before) {
					t.Fatalf("Nix fragment did not satisfy Go declaration for %s: %v", target.Kind, keys)
				}
			}
		})
	}
}

func selectFragment(name, kind string, claude, kiro, mcp json.RawMessage) ([]byte, error) {
	if kind == "settings" {
		if name == "claude" {
			return claude, nil
		}
		return kiro, nil
	}
	if name == "codex" {
		var text string
		err := json.Unmarshal(mcp, &text)
		return []byte(text), err
	}
	return mcp, nil
}
