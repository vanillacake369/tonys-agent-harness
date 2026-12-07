package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"tonys-agent-harness/core"

	"github.com/spf13/cobra"
)

func commandSetup(application core.Application) *cobra.Command {
	var previousHarness, claudeProject string
	setup := &cobra.Command{
		Use: "setup [SOURCE|empty]", Short: "Register a checkout and choose providers", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			source := argFirst(args)
			interactive := core.SetupTerminal()
			if !interactive && (previousHarness != "" || claudeProject != "") {
				return errors.New("Claude migration and project flags require interactive settings approval")
			}
			if !interactive && source == "" {
				if err := application.SetupRepository(); err != nil {
					return err
				}
				return RenderStatus(application)
			}
			details, err := application.SetupDetails(claudeProject)
			if err != nil {
				return err
			}
			req := core.SetupRequest{
				Details: details, Source: source, ClaudeLegacy: previousHarness, ClaudeProject: claudeProject,
			}
			if interactive {
				ok, err := promptSetup(cmd, &req)
				if err != nil || !ok {
					return err
				}
			}
			if err = application.ConfigureSetup(req); err != nil {
				return err
			}
			if req.Source == "empty" {
				fmt.Fprintln(cmd.ErrOrStderr(), "Add a capability to the workspace before applying.")
			}
			return RenderStatus(application)
		},
	}
	setup.Flags().StringVar(&previousHarness, "claude-legacy-harness", "", "Previous absolute Harness callback path")
	setup.Flags().StringVar(&claudeProject, "claude-project", "", "Absolute Claude project path for MCP approval")
	return setup
}

func promptSetup(cmd *cobra.Command, req *core.SetupRequest) (bool, error) {
	input, output := bufio.NewReader(cmd.InOrStdin()), cmd.ErrOrStderr()
	fmt.Fprintln(output, "Checkout:", req.Details.Repository)
	if req.Details.NeedsSource && req.Source == "" {
		source, err := setupInput(input, output, "Source directory or empty (Enter to register only): ")
		if err != nil {
			return setupInputResult(err)
		}
		req.Source = source
	}
	if req.Details.NeedsSource && req.Source == "" {
		return true, nil
	}
	ok, err := promptSkillApproval(input, output, req)
	if err != nil || !ok {
		return ok, err
	}
	return promptNativeApprovals(input, output, req)
}

func promptSkillApproval(input *bufio.Reader, output io.Writer, req *core.SetupRequest) (bool, error) {
	names, err := promptProviderNames(input, output, req.Details.Providers)
	if err != nil || len(names) == 0 {
		return setupInputResult(err)
	}
	message := fmt.Sprintf("Allow %s to read this checkout's entire skills runtime on apply? [y/N]: ",
		strings.Join(names, ", "))
	answer, err := setupInput(input, output, message)
	if err != nil {
		return setupInputResult(err)
	}
	if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
		fmt.Fprintln(output, "Setup cancelled.")
		return false, nil
	}
	req.Approve = names
	return true, nil
}

func promptNativeApprovals(input *bufio.Reader, output io.Writer, req *core.SetupRequest) (bool, error) {
	for _, target := range req.Details.Native {
		if ok, err := promptNativeTarget(input, output, req, target); err != nil || !ok {
			return ok, err
		}
	}
	return true, nil
}

func promptNativeTarget(input *bufio.Reader, output io.Writer, req *core.SetupRequest,
	target core.SetupNativeTarget) (bool, error) {
	if len(target.SettingsKeys) != 0 || target.RetiredSettings {
		if ok, err := promptNativeScope(input, output, req, target, "settings"); err != nil || !ok {
			return ok, err
		}
	}
	if len(target.MCPKeys) != 0 || target.RetiredMCP {
		return promptNativeScope(input, output, req, target, "mcp")
	}
	return true, nil
}

func promptNativeScope(input *bufio.Reader, output io.Writer, req *core.SetupRequest,
	target core.SetupNativeTarget, scope string) (bool, error) {
	names := map[string]string{"claude": "Claude", "codex": "Codex", "kiro": "Kiro"}
	name := names[target.Name]
	if name == "" {
		name = target.Name
	}
	keys, approved, label := target.SettingsKeys, target.CurrentSettings, "settings"
	switch scope {
	case "mcp":
		keys, approved, label = target.MCPKeys, target.CurrentMCP, "MCP"
	case "settings":
		if target.Name == "claude" && req.ClaudeLegacy != "" {
			fmt.Fprintln(output, "Previous Harness executable:", req.ClaudeLegacy)
		}
	}
	fmt.Fprintf(output, "%s %s target: %s (approved=%t)\n", name, label, target.Path, approved)
	if target.CurrentPath != "" && target.CurrentPath != target.Path {
		fmt.Fprintln(output, "Currently managed file:", target.CurrentPath)
	}
	fmt.Fprintln(output, "Managed keys:", strings.Join(keys, ", "))
	if scope == "mcp" {
		for _, endpoint := range target.PublicEndpoints {
			fmt.Fprintln(output, "Public MCP:", endpoint)
		}
	}
	prompt := "Manage these keys? [y/disable/Enter to keep current]: "
	if len(keys) == 0 {
		prompt = "Revoke the previous approval? [disable/Enter to keep current]: "
	}
	answer, err := setupInput(input, output, prompt)
	if err != nil {
		return setupInputResult(err)
	}
	switch strings.ToLower(answer) {
	case "", "n", "no":
		return true, nil
	case "y", "yes", "disable":
		enable := !strings.EqualFold(answer, "disable")
		if enable && len(keys) == 0 {
			return false, errors.New("enter disable or press Enter when there are no declared keys")
		}
		req.Native = append(req.Native, core.SetupNativeChoice{
			Name: target.Name, Kind: target.Kind, Scope: scope, Enable: enable,
		})
		return true, nil
	default:
		return false, errors.New("enter y, disable, or press Enter to keep the current settings choice")
	}
}

func promptProviderNames(in *bufio.Reader, out io.Writer, providers []core.SetupProvider) ([]string, error) {
	available, approved := []string{}, []string{}
	for _, p := range providers {
		if p.Approved {
			approved = append(approved, p.Name)
		} else {
			available = append(available, p.Name)
		}
	}
	fmt.Fprintln(out, "Already approved:", strings.Join(approved, " "))
	if len(available) == 0 {
		return nil, nil
	}
	fmt.Fprintln(out, "Available providers:", strings.Join(available, " "))
	line, err := setupInput(in, out, "Providers to approve (space-separated, Enter to keep current): ")
	if err != nil {
		return nil, err
	}
	names := strings.Fields(line)
	for _, name := range names {
		if !slices.Contains(available, name) && !slices.Contains(approved, name) {
			return nil, fmt.Errorf("unknown provider %q", name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

func setupInput(in *bufio.Reader, out io.Writer, prompt string) (string, error) {
	fmt.Fprint(out, prompt)
	line, err := in.ReadString('\n')
	return strings.TrimSpace(line), err
}

func setupInputResult(err error) (bool, error) {
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	return err == nil, err
}
