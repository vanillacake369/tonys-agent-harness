package provider

import (
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"tonys-agent-harness/core"
)

func TestClaudeTerminalArguments(t *testing.T) {
	t.Setenv("HARNESS_REPO", t.TempDir())
	forwarded := []string{"--permission-mode", "plan", "--continue"}
	args, err := claudeTerminalArgs("/opt/agent's tools/harness", forwarded)
	mustProviderTest(t, err)
	if len(args) < 2 || args[0] != "--settings" || !slices.Equal(args[2:], forwarded) {
		t.Fatalf("unexpected Claude args: %v", args)
	}
	var settings struct {
		EditorMode          string            `json:"editorMode"`
		VimInsertModeRemaps map[string]string `json:"vimInsertModeRemaps"`
		SpinnerTipsEnabled  *bool             `json:"spinnerTipsEnabled"`
		StatusLine          struct {
			Type                 string `json:"type"`
			Command              string `json:"command"`
			HideVimModeIndicator bool   `json:"hideVimModeIndicator"`
		} `json:"statusLine"`
	}
	mustProviderTest(t, json.Unmarshal([]byte(args[1]), &settings))
	if settings.EditorMode != "vim" || settings.VimInsertModeRemaps["jj"] != "<Esc>" ||
		settings.SpinnerTipsEnabled == nil || *settings.SpinnerTipsEnabled {
		t.Fatalf("unexpected terminal preferences: %+v", settings)
	}
	if settings.StatusLine.Type != "command" || !settings.StatusLine.HideVimModeIndicator {
		t.Fatalf("unexpected status line configuration: %+v", settings.StatusLine)
	}
	command := `set -- ` + settings.StatusLine.Command + `; printf '%s\n' "$@"`
	words, err := exec.Command("sh", "-c", command).Output()
	mustProviderTest(t, err)
	if string(words) != "/opt/agent's tools/harness\nprovider\nclaude-statusline\n" {
		t.Fatalf("status line command did not quote the binary path: %q", words)
	}
}

func TestClaudeStatusLineFormatsSessionAndWorkspace(t *testing.T) {
	dir := t.TempDir()
	command := exec.Command("git", "-C", dir, "init", "--quiet", "--template=", "-b", "review")
	mustProviderTest(t, command.Run())
	payload, err := json.Marshal(map[string]any{
		"model":          map[string]any{"display_name": "Sonnet"},
		"effort":         map[string]any{"level": "high"},
		"vim":            map[string]any{"mode": "NORMAL"},
		"context_window": map[string]any{"used_percentage": 42},
		"rate_limits": map[string]any{
			"five_hour": map[string]any{"used_percentage": 0},
			"seven_day": map[string]any{"used_percentage": 31},
		},
		"workspace": map[string]any{
			"current_dir": dir, "git_worktree": "review-task", "repo": map[string]any{"name": "harness"},
		},
	})
	mustProviderTest(t, err)
	var output strings.Builder
	mustProviderTest(t, core.RenderClaudeStatusLine(strings.NewReader(string(payload)), &output))
	expected := "Sonnet (high)  ·  ctx 42%  ·  5h 0%  ·  7d 31%  ·  NORMAL\n" +
		"harness  ·  git review  ·  wt review-task\n"
	if output.String() != expected {
		t.Fatalf("unexpected status line: %q", output.String())
	}
}

func TestClaudeStatusLineHandlesStartupWithoutUsage(t *testing.T) {
	var output strings.Builder
	payload := `{"model":{"id":"Claude\u001b\n"},"context_window":{"used_percentage":null}}`
	mustProviderTest(t, core.RenderClaudeStatusLine(strings.NewReader(payload), &output))
	if output.String() != "Claude  ·  ctx --\n" {
		t.Fatalf("unexpected startup status line: %q", output.String())
	}
}
