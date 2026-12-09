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
			if !interactive && source == "" && previousHarness == "" && claudeProject == "" {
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
			if claudeProject != "" {
				req.Native = append(req.Native, core.SetupNativeChoice{
					Name: "claude", Kind: "mcp", Scope: "mcp", Enable: true,
				})
			}
			if previousHarness != "" {
				req.Native = append(req.Native, core.SetupNativeChoice{
					Name: "claude", Kind: "settings", Scope: "settings", Enable: true,
				})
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
	setup.Flags().StringVar(&claudeProject, "claude-project", "", "Remember an absolute Claude MCP project path")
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
	return promptSkillApproval(input, output, req)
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
