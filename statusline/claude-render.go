package statusline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

type claudeUsage struct {
	Used *float64 `json:"used_percentage"`
}

type claudeStatus struct {
	CWD   string `json:"cwd"`
	Model struct {
		Name string `json:"display_name"`
		ID   string `json:"id"`
	} `json:"model"`
	Workspace struct {
		Directory string `json:"current_dir"`
		Worktree  string `json:"git_worktree"`
		Repo      struct {
			Name string `json:"name"`
		} `json:"repo"`
	} `json:"workspace"`
	Worktree struct {
		Name string `json:"name"`
	} `json:"worktree"`
	Context    claudeUsage `json:"context_window"`
	RateLimits struct {
		FiveHour claudeUsage `json:"five_hour"`
		SevenDay claudeUsage `json:"seven_day"`
	} `json:"rate_limits"`
	Effort struct {
		Level string `json:"level"`
	} `json:"effort"`
	Vim struct {
		Mode string `json:"mode"`
	} `json:"vim"`
}

func Render(input io.Reader, output io.Writer) error {
	var status *claudeStatus
	if err := json.NewDecoder(input).Decode(&status); err != nil || status == nil {
		return errors.New("invalid Claude Code status line input")
	}
	lines := []string{status.sessionLine()}
	if workspace := status.workspaceLine(); workspace != "" {
		lines = append(lines, workspace)
	}
	_, err := fmt.Fprintln(output, strings.Join(lines, "\n"))
	return err
}

func (status claudeStatus) sessionLine() string {
	model := firstClaudeLabel(status.Model.Name, status.Model.ID, "Claude")
	if effort := firstClaudeLabel(status.Effort.Level); effort != "" {
		model += " (" + effort + ")"
	}
	contextUsed := "--"
	if status.Context.Used != nil {
		contextUsed = fmt.Sprintf("%.0f%%", *status.Context.Used)
	}
	parts := []string{model, "ctx " + contextUsed}
	if used := status.RateLimits.FiveHour.Used; used != nil {
		parts = append(parts, fmt.Sprintf("5h %.0f%%", *used))
	}
	if used := status.RateLimits.SevenDay.Used; used != nil {
		parts = append(parts, fmt.Sprintf("7d %.0f%%", *used))
	}
	if mode := firstClaudeLabel(status.Vim.Mode); mode != "" {
		parts = append(parts, mode)
	}
	return strings.Join(parts, "  ·  ")
}

func (status claudeStatus) workspaceLine() string {
	directory := status.Workspace.Directory
	if directory == "" {
		directory = status.CWD
	}
	folder := ""
	if directory != "" {
		folder = filepath.Base(directory)
	}
	var parts []string
	if name := firstClaudeLabel(status.Workspace.Repo.Name, folder); name != "" {
		parts = append(parts, name)
	}
	if branch := claudeGitBranch(directory); branch != "" {
		parts = append(parts, "git "+branch)
	}
	if tree := firstClaudeLabel(status.Workspace.Worktree, status.Worktree.Name); tree != "" {
		parts = append(parts, "wt "+tree)
	}
	return strings.Join(parts, "  ·  ")
}

func firstClaudeLabel(values ...string) string {
	for _, value := range values {
		label := strings.Map(func(r rune) rune {
			if unicode.IsPrint(r) {
				return r
			}
			return -1
		}, value)
		if label != "" {
			return label
		}
	}
	return ""
}

/*
상태줄 갱신은 입력 편집 중에도 발생한다. Git 조회 시간을 제한하고 저장소가
없거나 조회할 수 없으면 브랜치 항목만 생략한다.
*/
func claudeGitBranch(directory string) string {
	if directory == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	command := exec.CommandContext(ctx, "git", "-C", directory, "symbolic-ref", "--quiet", "--short", "HEAD")
	command.WaitDelay = 50 * time.Millisecond
	branch, err := command.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "detached"
	}
	if err != nil {
		return ""
	}
	return firstClaudeLabel(strings.TrimSpace(string(branch)))
}
