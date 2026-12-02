package provider

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"tonys-agent-harness/core"

	"github.com/spf13/cobra"
)

func commandClaude() *cobra.Command {
	return &cobra.Command{
		Use:                "claude [CLAUDE_ARGS...]",
		Short:              "Launch Claude Code with the Harness terminal settings",
		DisableFlagParsing: true,
		RunE:               func(_ *cobra.Command, args []string) error { return launchClaude(args) },
	}
}

func commandClaudeStatusLine() *cobra.Command {
	return &cobra.Command{
		Use:    "claude-statusline",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return core.RenderClaudeStatusLine(cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
}

func commandConfigure(application core.Application) *cobra.Command {
	return &cobra.Command{
		Use:       "configure claude",
		Short:     "Set up terminal preferences for native Claude Code sessions",
		ValidArgs: []string{"claude"},
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		RunE:      func(cmd *cobra.Command, _ []string) error { return configureClaude(cmd, application) },
	}
}

func configureClaude(cmd *cobra.Command, application core.Application) error {
	harness, err := stableHarnessPath()
	if err != nil {
		return err
	}
	result, err := application.ConfigureClaude(harness)
	if err != nil && !result.Changed {
		return err
	}
	state := "UP_TO_DATE"
	if result.Changed {
		state = "CONFIGURED"
	}
	fmt.Fprintln(cmd.OutOrStdout(), state+": "+result.Path)
	if result.Backup != "" {
		fmt.Fprintln(cmd.OutOrStdout(), "Backup: "+result.Backup)
	}
	return err
}

/*
Claude는 이 경로를 다음 세션에서도 호출한다. 설치 래퍼의 경로를 저장해
Nix 세대 경로가 바뀌어도 현재 Harness 실행 파일을 사용한다.
*/
func stableHarnessPath() (string, error) {
	path, err := exec.LookPath(os.Args[0])
	if err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

/*
Claude에 세션 단위 설정을 전달해 기존 사용자 설정의 소유권을 유지한다.
프로세스를 교체해 Claude가 터미널과 종료 상태를 직접 관리하게 한다.
*/
func launchClaude(args []string) error {
	claude, err := exec.LookPath("claude")
	if err != nil {
		return fmt.Errorf("find Claude Code on PATH: %w", err)
	}
	harness, err := os.Executable()
	if err != nil {
		return err
	}
	launchArgs, err := claudeTerminalArgs(harness, args)
	if err != nil {
		return err
	}
	return syscall.Exec(claude, append([]string{"claude"}, launchArgs...), os.Environ())
}

func claudeTerminalArgs(harness string, args []string) ([]string, error) {
	settings, err := json.Marshal(core.ClaudeTerminalSettings(harness))
	if err != nil {
		return nil, err
	}
	return append([]string{"--settings", string(settings)}, args...), nil
}
