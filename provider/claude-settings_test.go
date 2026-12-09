package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"tonys-agent-harness/core"
)

func TestClaudeSettingsRetainsUntouchedJSON(t *testing.T) {
	before := []byte("{\n\t\"hooks\" : { \"keep\" : \"\\u0061\" },\n\t\"editorMode\" : \"normal\",\n" +
		"\t\"vimInsertModeRemaps\" : { \"kk\" : \"<Esc>\" }\n}\n")
	desired := map[string]json.RawMessage{
		"editorMode":          json.RawMessage(`"vim"`),
		"vimInsertModeRemaps": json.RawMessage(`{"jj":"<Esc>"}`),
	}

	after, keys, err := mergeClaudeSettings(core.NativeMerge{Before: before}, desired)
	if err != nil || !slices.Equal(keys, []string{"editorMode", "vimInsertModeRemaps"}) {
		t.Fatalf("merge = %v, %v", keys, err)
	}
	want := bytes.ReplaceAll(before, []byte(`"normal"`), []byte(`"vim"`))
	want = bytes.ReplaceAll(want, []byte(`"kk" : "<Esc>"`), []byte(`"kk" : "<Esc>", "jj" : "<Esc>"`))
	if !bytes.Equal(after, want) {
		t.Fatalf("JSON changed outside managed values: %s", after)
	}

	again, keys, err := mergeClaudeSettings(core.NativeMerge{Before: after}, desired)
	if err != nil || len(keys) != 0 || !bytes.Equal(again, after) {
		t.Fatalf("second merge = %v, %v", keys, err)
	}
}

func TestClaudeSettingsRejectsAmbiguousOrInvalidJSON(t *testing.T) {
	for _, before := range []string{
		"",
		"null",
		"{",
		`{} {}`,
		`{"editorMode":34}`,
		`{"editorMode":"vim","editorMode":"normal"}`,
		`{"vimInsertModeRemaps":{"jj":"old","j\u006a":"<Esc>"}}`,
		`{"statusLine":{"type":"command","command":"keep-me","command":"other"}}`,
		`{"statusLine":{"type":"command","command":" "}}`,
	} {
		t.Run(before, func(t *testing.T) {
			desired := claudeDefaultSettings()
			desired["editorMode"] = json.RawMessage(`"vim"`)
			desired["vimInsertModeRemaps"] = json.RawMessage(`{"jj":"<Esc>"}`)
			after, keys, err := mergeClaudeSettings(core.NativeMerge{Before: []byte(before)}, desired)
			if err == nil || after != nil || len(keys) != 0 || strings.Contains(err.Error(), "keep-me") {
				t.Fatalf("invalid JSON merge = %v, %v", keys, err)
			}
		})
	}
}

func TestClaudeCatalogCannotSpecifyACommand(t *testing.T) {
	desired := claudeDefaultSettings()
	if err := validateClaudePreferences(desired); err == nil {
		t.Fatal("catalog accepted a statusLine command declaration")
	}
	desired["statusLine"] = json.RawMessage(`{"type":"command","command":"secret-fixture"}`)
	after, keys, err := mergeClaudeSettings(core.NativeMerge{}, desired)
	if err == nil || after != nil || len(keys) > 0 || strings.Contains(err.Error(), "secret-fixture") {
		t.Fatalf("arbitrary command merge = %v, %v", keys, err)
	}
	if err := validateClaudePreferences(map[string]json.RawMessage{
		"vimInsertModeRemaps": json.RawMessage(`{"jk":"<Esc>"}`),
	}); err == nil {
		t.Fatal("catalog accepted an unsupported Vim remap")
	}
}

func TestClaudeDefaultStatusLineIsSafeAndHasFallbacks(t *testing.T) {
	var line struct{ Type, Command string }
	if err := json.Unmarshal(claudeDefaultSettings()["statusLine"], &line); err != nil || line.Type != "command" {
		t.Fatalf("invalid embedded statusLine type: %v", err)
	}

	for _, tc := range []struct {
		name, stdin, want string
		missingJQ         bool
	}{
		{"all fields", `{"model":{"display_name":"Opus"},"workspace":{"current_dir":"/x/project/"},
			"effort":{"level":"high"},"context_window":{"remaining_percentage":57.1},
			"rate_limits":{"five_hour":{"used_percentage":23.5},"seven_day":{"used_percentage":41.2}}}`,
			"Opus (high) | project | ctx 57% left | 5h 77% left | 7d 59% left\n", false},
		{"used context fallback and one limit", `{"cwd":"/","context_window":{"used_percentage":80},
			"rate_limits":{"seven_day":{"used_percentage":100}}}`, "Claude | / | ctx 20% left | 7d 0% left\n", false},
		{"invalid optional fields", `{"effort":{"level":"unknown"},"context_window":{"remaining_percentage":101},
			"rate_limits":{"five_hour":{"used_percentage":-1},"seven_day":{"used_percentage":"42"}}}`,
			"Claude | -- | ctx --\n", false},
		{"missing percentage", `{"model":{"id":"sonnet"},"cwd":"/x/pkg"}`, "sonnet | pkg | ctx --\n", false},
		{"output data only", `{"model":{"display_name":"A\u001b[31m\u0085\u202eB$(printf injected)"},
			"workspace":{"current_dir":"/repo/p\u0000kg\n\r\u2028"},
			"context_window":{"used_percentage":"0"}}`, "AB$(printf injected) | pkg | ctx --\n", false},
		{"empty input", "", "Claude\n", false},
		{"malformed input", `{"cwd":"/x"}{`, "Claude\n", false},
		{"multiple objects", `{}{}`, "Claude\n", false},
		{"invalid root", `[]`, "Claude\n", false},
		{"jq unavailable", "{}", "Claude\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.missingJQ {
				t.Setenv("PATH", t.TempDir())
			}
			if _, err := exec.LookPath("jq"); err != nil && !tc.missingJQ {
				t.Skip("jq is unavailable for the statusLine fixture")
			}
			cmd := exec.Command("/bin/sh", "-c", line.Command)
			cmd.Stdin = strings.NewReader(tc.stdin)
			out, err := cmd.CombinedOutput()
			if err != nil || string(out) != tc.want {
				t.Fatalf("fixture statusLine = %q, %v; want %q", out, err, tc.want)
			}
		})
	}
}

func BenchmarkClaudeSettingsMerge(b *testing.B) {
	desired := map[string]json.RawMessage{"editorMode": json.RawMessage(`"vim"`)}
	for _, size := range []int{2 << 10, 64 << 10, 1 << 20} {
		for _, sample := range []struct {
			label, tail string
			change      bool
		}{
			{"missing", "}", true},
			{"unchanged", `,"editorMode":"vim"}`, false},
			{"change", `,"editorMode":"normal"}`, true},
			{"invalid", `,"editorMode":10}`, false},
		} {
			b.Run(fmt.Sprintf("%d/%s", size, sample.label), func(b *testing.B) {
				before := []byte(`{"fixture":"` + strings.Repeat("a", size) + `"` + sample.tail)
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					_, keys, err := mergeClaudeSettings(core.NativeMerge{Before: before}, desired)
					if (err != nil) != (sample.label == "invalid") || (len(keys) == 1) != sample.change {
						b.Fatal("unexpected merge")
					}
				}
			})
		}
	}
}
