package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"tonys-agent-harness/cli"
	"tonys-agent-harness/core"

	"github.com/spf13/cobra"
)

func commandSetup(application core.Application) *cobra.Command {
	var previousHarness string
	setup := &cobra.Command{
		Use: "setup [SOURCE|empty]", Short: "Register a checkout and choose providers", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			source := argFirst(args)
			interactive := core.SetupTerminal()
			if !interactive && previousHarness != "" {
				return errors.New("--claude-legacy-harness requires interactive profile approval")
			}
			if !interactive && source == "" {
				if err := application.SetupRepository(); err != nil {
					return err
				}
				return cli.RenderStatus(application)
			}
			details, err := application.SetupDetails()
			if err != nil {
				return err
			}
			req := core.SetupRequest{Details: details, Source: source, ClaudeLegacy: previousHarness}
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
			return cli.RenderStatus(application)
		},
	}
	setup.Flags().StringVar(&previousHarness, "claude-legacy-harness", "", "Previous absolute Harness callback path")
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
	return promptClaudeApproval(input, output, req)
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

func promptClaudeApproval(input *bufio.Reader, output io.Writer, req *core.SetupRequest) (bool, error) {
	if req.Details.ClaudeCurrent != "" {
		fmt.Fprintln(output, "Current managed Claude profile:", req.Details.ClaudeCurrent)
	}
	fmt.Fprintln(output, "Claude settings target:", req.Details.ClaudeProfile)
	if req.ClaudeLegacy != "" {
		fmt.Fprintln(output, "Previous Harness executable:", req.ClaudeLegacy)
	}
	fmt.Fprintln(output, "Apply can manage editorMode, vimInsertModeRemaps.jj, spinnerTipsEnabled, "+
		"statusLine.type, statusLine.command, statusLine.hideVimModeIndicator, and the renderer file.")
	answer, err := setupInput(input, output, "Manage this profile? [y/disable/Enter to keep current]: ")
	if err != nil {
		return setupInputResult(err)
	}
	switch strings.ToLower(answer) {
	case "", "n", "no":
	case "y", "yes":
		req.ClaudeChoice = "enable"
	case "disable":
		req.ClaudeChoice = "disable"
	default:
		return false, errors.New("enter y, disable, or press Enter to keep the current Claude settings choice")
	}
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
