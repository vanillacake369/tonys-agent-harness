package provider

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"tonys-agent-harness/core"

	"github.com/spf13/cobra"
)

//go:embed provider-catalog.json
var legacyClaudeCatalog []byte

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
	var preview bool
	cmd := &cobra.Command{
		Use:       "configure claude",
		Short:     "Apply or preview Claude Code user settings",
		ValidArgs: []string{"claude"},
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return configureClaude(cmd, application, preview)
		},
	}
	cmd.Flags().BoolVar(&preview, "dry-run", false, "Preview setting keys without writing")
	return cmd
}

func configureClaude(cmd *cobra.Command, application core.Application, preview bool) error {
	result, err := application.ConfigureClaude(preview)
	out := cmd.OutOrStdout()
	if result.Backup != "" {
		defer fmt.Fprintln(out, "Backup:", result.Backup)
	}
	if err != nil {
		return err
	}
	state := "UP_TO_DATE"
	if result.Changed && preview {
		state = "PLANNED"
	} else if result.Changed {
		state = "CONFIGURED"
	}
	fmt.Fprintln(out, state+": "+result.Path)
	if len(result.Keys) != 0 {
		fmt.Fprintln(out, "Settings:", strings.Join(result.Keys, ", "))
	}
	return nil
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
	declaration, err := core.ClaudeTerminalSettings(legacyClaudeCatalog, harness)
	if err != nil {
		return nil, err
	}
	settings, err := json.Marshal(declaration)
	if err != nil {
		return nil, err
	}
	return append([]string{"--settings", string(settings)}, args...), nil
}
