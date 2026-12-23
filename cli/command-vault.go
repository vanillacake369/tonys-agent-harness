package cli

import (
	"errors"
	"fmt"
	"github.com/spf13/cobra"
	"tonys-agent-harness/core"
)

func VaultCommand(application core.Application) *cobra.Command {
	cmd := &cobra.Command{Use: "vault", Short: "Inspect and restore local Vault history", Args: cobra.NoArgs}
	cmd.AddCommand(commandVaultHistory(application), commandVaultRestore(application), &cobra.Command{
		Use: "relocate OLD_PATH", Short: "Attach history after moving the Vault file", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := application.RelocateVaultHistory(args[0]); err != nil {
				return err
			}
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "RELOCATED")
			return err
		},
	})
	return cmd
}

func commandVaultHistory(application core.Application) *cobra.Command {
	var format string
	cmd := &cobra.Command{Use: "history", Short: "List stored Vault versions without decryption", Args: cobra.NoArgs}
	cmd.PreRunE = func(_ *cobra.Command, _ []string) error { return formatValidate(format, "text", "json") }
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		report, err := application.ReadVaultHistory()
		if err != nil {
			return err
		}
		if format == "json" {
			return WriteJSON(report)
		}
		return renderVaultHistory(cmd, report)
	}
	cmd.Flags().StringVar(&format, "format", "text", "Output: text or json")
	return cmd
}

func renderVaultHistory(cmd *cobra.Command, report core.VaultHistoryReport) error {
	out := cmd.OutOrStdout()
	if len(report.Versions) == 0 {
		_, err := fmt.Fprintln(out, "No Vault history yet; it starts with the next saved change")
		return err
	}
	for _, v := range report.Versions {
		if _, err := fmt.Fprintf(out, "%s time=%s kind=%s result=%s current=%t\n",
			v.ID, v.Time, v.Kind, v.Result, v.Current); err != nil {
			return err
		}
	}
	if report.Unfinished {
		_, err := fmt.Fprintf(out, "Next: %s to finish the interrupted save\n", report.Next)
		return err
	}
	if !report.CurrentRecorded {
		_, err := fmt.Fprintln(out, "WARNING: the current Vault was changed outside this history")
		return err
	}
	return nil
}

func commandVaultRestore(application core.Application) *cobra.Command {
	var plan bool
	var format string
	cmd := &cobra.Command{Use: "restore ID", Short: "Restore a stored Vault version; Runtime and pins stay unchanged",
		Args: cobra.ExactArgs(1)}
	cmd.PreRunE = func(_ *cobra.Command, _ []string) error { return formatValidate(format, "text", "json") }
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		report, err := application.RestoreVault(args[0], plan)
		if report.Result == "" {
			return err
		}
		if format == "json" {
			return errors.Join(WriteJSON(report), err)
		}
		return errors.Join(renderVaultRestore(cmd, report), err)
	}
	cmd.Flags().BoolVar(&plan, "dry-run", false, "Verify and preview without changing the Vault")
	cmd.Flags().StringVar(&format, "format", "text", "Output: text or json")
	return cmd
}

func renderVaultRestore(cmd *cobra.Command, r core.VaultRestoreReport) error {
	out := cmd.OutOrStdout()
	if _, err := fmt.Fprintf(out,
		"%s\nvault_changed=%t\nruntime_changed=%t\nsource_pins_changed=%t\ndeployment_ready=%s\n",
		r.Result, r.VaultChanged, r.RuntimeChanged, r.SourcePinsChanged, r.DeploymentReady); err != nil {
		return err
	}
	for _, change := range r.Changes {
		if _, err := fmt.Fprintln(out, change); err != nil {
			return err
		}
	}
	if !r.Comparable {
		if _, err := fmt.Fprintln(out, "WARNING: the current Vault cannot be read; changes are unknown"); err != nil {
			return err
		}
	}
	for _, warning := range r.Warnings {
		if _, err := fmt.Fprintln(out, "WARNING:", warning); err != nil {
			return err
		}
	}
	if r.VaultChanged {
		if _, err := fmt.Fprintln(out, "NOTE: a workspace open in another state directory "+
			"cannot be saved until it is reconciled with the restored Vault"); err != nil {
			return err
		}
	}
	if r.Result != "RESTORED" {
		return nil
	}
	_, err := fmt.Fprintln(out, "Next: harness apply --dry-run")
	return err
}
