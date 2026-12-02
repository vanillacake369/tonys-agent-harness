package statusline

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestClaudeStatusLineFormatsSessionAndWorkspace(t *testing.T) {
	dir := t.TempDir()
	command := exec.Command("git", "-C", dir, "init", "--quiet", "--template=", "-b", "review")
	mustRenderTest(t, command.Run())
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
	mustRenderTest(t, err)
	var output strings.Builder
	mustRenderTest(t, Render(strings.NewReader(string(payload)), &output))
	expected := "Sonnet (high)  ·  ctx 42%  ·  5h 0%  ·  7d 31%  ·  NORMAL\n" +
		"harness  ·  git review  ·  wt review-task\n"
	if output.String() != expected {
		t.Fatalf("unexpected status line: %q", output.String())
	}
}

func TestClaudeStatusLineHandlesStartupWithoutUsage(t *testing.T) {
	var output strings.Builder
	payload := `{"model":{"id":"Claude\u001b\n"},"context_window":{"used_percentage":null}}`
	mustRenderTest(t, Render(strings.NewReader(payload), &output))
	if output.String() != "Claude  ·  ctx --\n" {
		t.Fatalf("unexpected startup status line: %q", output.String())
	}
}

func mustRenderTest(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
