package provider

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"tonys-agent-harness/core"
)

func TestClaudeMigratesOnlyExactApprovedLegacyCommand(t *testing.T) {
	executable := filepath.Join(claudeProfileFixture(t), "old harness")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
		t.Fatal(err)
	}
	command := "'" + strings.ReplaceAll(executable, "'", "'\"'\"'") + "' provider claude-statusline"
	before := []byte(fmt.Sprintf(
		`{ "statusLine" : { "hideVimModeIndicator":true, "type": "command", "command": %q, "padding": 5 },
  "subagentStatusLine":{"command":"user-command"} }`, command,
	))
	if inferred, err := claudeLegacyApproval(before, ""); err != nil || inferred != "" {
		t.Fatalf("inferred approval = %q, %v", inferred, err)
	}
	if _, err := claudeLegacyApproval(before, executable+"-other"); err == nil {
		t.Fatal("unrelated executable approved")
	}
	approval, err := claudeLegacyApproval(before, executable)
	if err != nil || approval != command {
		t.Fatalf("explicit approval = %q, %v", approval, err)
	}

	desired := claudeDefaultSettings()
	for _, wrong := range []string{"", approval + " extra"} {
		after, keys, err := mergeClaudeSettings(core.NativeMerge{Before: before, Legacy: wrong}, desired)
		if err == nil || after != nil || len(keys) != 0 || strings.Contains(err.Error(), command) {
			t.Fatalf("unapproved callback merge = %v, %v", keys, err)
		}
	}
	after, keys, err := mergeClaudeSettings(core.NativeMerge{Before: before, Legacy: approval}, desired)
	if err != nil || !slices.Equal(keys, []string{"statusLine"}) ||
		!json.Valid(after) || !bytes.Contains(after, []byte(`"hideVimModeIndicator":true`)) ||
		!bytes.Contains(after, []byte(`"padding": 5`)) ||
		!bytes.Contains(after, []byte(`"subagentStatusLine":{"command":"user-command"}`)) {
		t.Fatalf("migration = %s, %v, %v", after, keys, err)
	}

	again, keys, err := mergeClaudeSettings(core.NativeMerge{Before: after, Legacy: approval}, desired)
	if err != nil || len(keys) != 0 || !bytes.Equal(again, after) {
		t.Fatalf("canonical statusLine merge = %v, %v", keys, err)
	}
}

func TestClaudeMigratesOwnedIntactHashedRenderer(t *testing.T) {
	for _, label := range []string{"intact", "intact legacy flag", "unowned", "missing", "wrong hash", "mode",
		"shared directory", "symlink", "hard link", "lookalike command"} {
		t.Run(label, func(t *testing.T) {
			root := claudeProfileFixture(t)
			payload := []byte("synthetic renderer")
			digest := fmt.Sprintf("%x", sha256.Sum256(payload))
			path := filepath.Join(root, "harness", "claude-statusline", digest, "claude-statusline")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			command := "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
			switch label {
			case "wrong hash":
				payload = []byte("different renderer")
			case "lookalike command":
				command += " ; printf unsafe"
			}

			if label != "missing" {
				if err := os.WriteFile(path, payload, 0700); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			switch label {
			case "mode":
				err = os.Chmod(path, 0755)
			case "shared directory":
				err = os.Chmod(filepath.Dir(path), 0720)
			case "symlink", "hard link":
				target := filepath.Join(root, "copy")
				if err = os.Rename(path, target); err != nil {
					t.Fatal(err)
				}
				if label == "symlink" {
					err = os.Symlink(target, path)
				} else {
					err = os.Link(target, path)
				}
			}
			if err != nil {
				t.Fatal(err)
			}

			legacyFlag := label == "intact legacy flag"
			before := []byte(fmt.Sprintf(`{"statusLine":{"type":"command","command":%q,
			"hideVimModeIndicator":%t,"padding":1}}`, command, legacyFlag))
			after, keys, err := mergeClaudeSettings(core.NativeMerge{
				Before: before, Path: filepath.Join(root, "settings.json"), Owned: label != "unowned",
			}, claudeDefaultSettings())
			if label == "intact" || legacyFlag {
				hasVimFlag := bytes.Contains(after, []byte(`"hideVimModeIndicator":false`))
				if err != nil || len(keys) != 1 || hasVimFlag == legacyFlag ||
					bytes.Contains(after, []byte(`"hideVimModeIndicator":true`)) {
					t.Fatalf("verified hashed callback merge = %v, %v", keys, err)
				}
				got, readErr := os.ReadFile(path)
				if readErr != nil || !bytes.Equal(got, payload) {
					t.Fatalf("migration touched rollback asset: %v", readErr)
				}
				return
			}
			if err == nil || after != nil || len(keys) != 0 || strings.Contains(err.Error(), command) {
				t.Fatalf("unsafe hashed callback merge = %v, %v", keys, err)
			}
		})
	}
}

func claudeProfileFixture(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "profile's files")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	return root
}
