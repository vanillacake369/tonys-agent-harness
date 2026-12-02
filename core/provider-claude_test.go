package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeSettingsPlanUsesOnlyApprovedDeclaration(t *testing.T) {
	for _, bad := range []string{
		`{"providers":[{"Name":"claude","Settings":{"editorMode":"vim"}}]}`,
		`{"providers":[{"name":"claude","settings":{"statusLine":{"command":"fixture"}}}]}`,
		`{"providers":[{"name":"claude","settings":{"vimInsertModeRemaps":{"jk":"<Esc>"}}}]}`,
	} {
		if _, err := parseClaudeDeclaration([]byte(bad)); err == nil {
			t.Fatalf("accepted invalid declaration: %s", bad)
		}
	}
	desired, err := parseClaudeDeclaration([]byte(
		`{"providers":[{"name":"claude","settings":{"editorMode":"normal","spinnerTipsEnabled":false}}]}`))
	must(t, err)
	before := []byte(`{ "spinnerTipsEnabled" : false, "editorMode": "normal" }`)
	after, keys, err := planClaudeSettings(before, desired)
	must(t, err)
	if string(after) != string(before) || len(keys) != 0 {
		t.Fatalf("semantic no-op replanned settings: %s %v", after, keys)
	}
	if _, _, err = planClaudeSettings([]byte(`{"editorMode":23}`), desired); err == nil {
		t.Fatal("invalid user setting type accepted")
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

func TestClaudeConfigurationRejectsReplacedProfile(t *testing.T) {
	root := filepath.Join(temp(t), "claude")
	path := filepath.Join(root, "settings.json")
	put(t, path, "{}")
	original, err := os.Lstat(root)
	must(t, err)
	must(t, os.Rename(root, root+"-original"))
	put(t, path, "{}")
	if err = compareClaudeSettings(path, []byte("{}"), original); err == nil {
		t.Fatal("configuration moved to a directory outside its lock")
	}
	after, err := os.ReadFile(path)
	must(t, err)
	if string(after) != "{}" {
		t.Fatal("replacement profile changed")
	}
}
