package provider

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

const codexConfigFixture = `# Personal settings
model = "gpt-5"
instructions = """
[tui]
status_line = ["sample text in instructions"]
"""

[profiles.work.tui]
status_line = ["context-used"]

[tui] # Layout
status_line = ['model-with-reasoning'] # Keep this comment
animations = false

[mcp_servers.local]
command = "test-command"
args = ["test-arg"]

[projects."/test/work"]
trust_level = "trusted"
`

func TestMergeCodexConfigPreservesUnmanagedTOML(t *testing.T) {
	var desired = map[string]json.RawMessage{
		"tui.status_line":        json.RawMessage(`["model-name","context-remaining"]`),
		"mcp_servers.remote.url": json.RawMessage(`"https://example.test/mcp"`),
	}
	var before = []byte(codexConfigFixture)
	var after, keys, err = mergeCodexConfig(before, desired, true)
	if err != nil {
		t.Fatal(err)
	}
	var expect = strings.Replace(
		codexConfigFixture, "['model-with-reasoning']", "['model-name', 'context-remaining']", 1,
	)
	expect += "\n[mcp_servers.remote]\nurl = 'https://example.test/mcp'\n"
	if string(after) != expect || !slices.Equal(keys, []string{"mcp_servers.remote.url", "tui.status_line"}) {
		t.Fatalf("unexpected merge, %v keys\n%s", keys, after)
	}
	var repeated, repeatedKeys, repeatErr = mergeCodexConfig(after, desired, true)
	if repeatErr != nil || !bytes.Equal(after, repeated) || len(repeatedKeys) != 0 {
		t.Fatalf("second merge changed configuration, %v keys, %v error", repeatedKeys, repeatErr)
	}
}

func TestMergeCodexConfigMatchesEquivalentTOML(t *testing.T) {
	var desired = map[string]json.RawMessage{
		"tui.status_line":        json.RawMessage(`["model-name","context-remaining"]`),
		"mcp_servers.remote.url": json.RawMessage(`"https://example.test/mcp"`),
	}
	for _, test := range []struct {
		name   string
		before string
	}{
		{"qualified keys", `"t\u0075i" . 'status_line' = [ 'model-name' , 'context-remaining', ]
"mcp_servers" . "remote" . 'url' = 'https://example.test/mcp'`},
		{"inline tables", `tui = { status_line = ['model-name', 'context-remaining'] }
mcp_servers = { remote = { url = 'https://example.test/mcp', enabled = false } }`},
		{"quoted tables", `['tui']
status_line = [
  'model-name', # first item
  'context-remaining',
]
['mcp_servers'."remot\u0065"]
url = 'https://example.test/mcp' # user endpoint`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var after, keys, err = mergeCodexConfig([]byte(test.before), desired, false)
			if err != nil || string(after) != test.before || len(keys) != 0 {
				t.Fatalf("equivalent settings changed, %v keys, %v error", keys, err)
			}
		})
	}
}

func TestMergeCodexConfigEditsQualifiedKeysAndExistingTables(t *testing.T) {
	for _, test := range []struct {
		name   string
		before string
		after  string
	}{
		{
			"qualified replacement",
			`'tui' . "status_lin\u0065" = [ 'old' ] # preserve this`,
			`'tui' . "status_lin\u0065" = ['model-name'] # preserve this`,
		},
		{
			"qualified insertion",
			"tui.animations = true # keep\n[profiles.work]\nmodel = 'test-model'",
			"tui.animations = true # keep\ntui.status_line = ['model-name']\n[profiles.work]\nmodel = 'test-model'",
		},
		{
			"quoted existing table",
			"['tui'] # keep\r\n# user comment\r\nanimations = true",
			"['tui'] # keep\r\nstatus_line = ['model-name']\r\n# user comment\r\nanimations = true",
		},
		{
			"implicitly defined table",
			"[tui.extra]\nsetting = true",
			"[tui.extra]\nsetting = true\n\n[tui]\nstatus_line = ['model-name']\n",
		},
		{
			"missing file",
			"",
			"[tui]\nstatus_line = ['model-name']\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var desired = map[string]json.RawMessage{"tui.status_line": json.RawMessage(`["model-name"]`)}
			var after, keys, err = mergeCodexConfig([]byte(test.before), desired, true)
			if err != nil || string(after) != test.after || !slices.Equal(keys, []string{"tui.status_line"}) {
				t.Fatalf("unexpected merge, %v keys, %v error\n%s", keys, err, after)
			}
		})
	}
}

func TestMergeCodexConfigAddsOnlyRequestedEndpointSettings(t *testing.T) {
	var before = `[mcp_servers."empt\u0079"] # keep empty server heading`
	var desired = map[string]json.RawMessage{
		"mcp_servers.remote.url": json.RawMessage(`"https://remote.example.test/mcp"`),
		"mcp_servers.empty.url":  json.RawMessage(`"https://empty.example.test/mcp"`),
	}
	var want = before + `
url = 'https://empty.example.test/mcp'

[mcp_servers.remote]
url = 'https://remote.example.test/mcp'
`
	var after, keys, err = mergeCodexConfig([]byte(before), desired, false)
	if err != nil || string(after) != want || !slices.Equal(keys, []string{
		"mcp_servers.empty.url", "mcp_servers.remote.url",
	}) {
		t.Fatalf("unexpected endpoint additions, %v keys, %v error\n%s", keys, err, after)
	}
}

func TestMergeCodexConfigRejectsUnsafeChanges(t *testing.T) {
	for _, test := range []struct {
		name   string
		before string
		key    string
		value  json.RawMessage
		owned  bool
	}{
		{"unowned status line", "[tui]\nstatus_line = ['model-name']", "tui.status_line",
			json.RawMessage(`["context-remaining"]`), false},
		{"owned conflicting URL", "[mcp_servers.remote]\nurl = 'https://existing-secret.test/mcp'",
			"mcp_servers.remote.url", json.RawMessage(`"https://desired-secret.test/mcp"`), true},
		{"different transport", "[mcp_servers.remote]\ncommand = 'test-command'", "mcp_servers.remote.url",
			json.RawMessage(`"https://desired-secret.test/mcp"`), false},
		{"credentials without endpoint", "[mcp_servers.remote]\nbearer_token_env_var = 'CONFIGURED_SECRET'",
			"mcp_servers.remote.url", json.RawMessage(`"https://desired-secret.test/mcp"`), true},
		{"commented array", "[tui]\nstatus_line = [\n'model-name', # existing-secret\n]", "tui.status_line",
			json.RawMessage(`["context-remaining"]`), true},
		{"inline mutation", "tui = { status_line = ['model-name'] }", "tui.status_line",
			json.RawMessage(`["context-remaining"]`), true},
		{"closed table", "mcp_servers = { local = { enabled = false } }", "mcp_servers.remote.url",
			json.RawMessage(`"https://desired-secret.test/mcp"`), false},
		{"wrong shape", "[[tui]]\nstatus_line = ['model-name']", "tui.status_line",
			json.RawMessage(`["context-remaining"]`), true},
		{"invalid TOML", "test = @existing-secret", "tui.status_line",
			json.RawMessage(`["context-remaining"]`), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var before = []byte(test.before)
			var desired = map[string]json.RawMessage{test.key: test.value}
			var after, keys, err = mergeCodexConfig(before, desired, test.owned)
			if err == nil || after != nil || len(keys) != 0 || string(before) != test.before {
				t.Fatalf("expected an atomic conflict, %v keys, %v error", keys, err)
			}
			var leaksEndpoint = strings.Contains(err.Error(), "existing-secret") ||
				strings.Contains(err.Error(), "desired-secret")
			if leaksEndpoint || strings.Contains(err.Error(), "CONFIGURED_SECRET") {
				t.Fatal("the diagnostic revealed private configuration content")
			}
		})
	}
}

func BenchmarkMergeCodexConfig(b *testing.B) {
	var before = []byte(codexConfigFixture)
	var desired = map[string]json.RawMessage{
		"tui.status_line":        json.RawMessage(`["model-name","context-remaining"]`),
		"mcp_servers.remote.url": json.RawMessage(`"https://example.test/mcp"`),
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, _, err := mergeCodexConfig(before, desired, true); err != nil {
			b.Fatal(err)
		}
	}
}
