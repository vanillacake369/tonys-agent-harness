package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/spf13/cobra"
	"os"
	"strings"
	"tonys-agent-harness/core"
)

func ProviderCommand(application core.Application) *cobra.Command {
	var cmd = &cobra.Command{
		Use: "provider [command]", Short: "Manage provider links", Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) { cmd.HelpFunc()(cmd, nil) },
	}
	var status = commandProviderStatus(application)
	cmd.AddCommand(status, &cobra.Command{
		Use: "connect NAME", Short: "Approve provider access", Args: cobra.ExactArgs(1),
		ValidArgsFunction: providerCompletion(application),
		RunE:              func(_ *cobra.Command, args []string) error { return application.Connect(args[0]) },
	}, &cobra.Command{
		Use: "disconnect NAME", Short: "Remove managed link", Args: cobra.ExactArgs(1),
		ValidArgsFunction: providerCompletion(application),
		RunE:              func(_ *cobra.Command, args []string) error { return application.Disconnect(args[0]) },
	})
	return cmd
}

func commandProviderStatus(application core.Application) *cobra.Command {
	var format string
	var verbose bool
	var cmd = &cobra.Command{Use: "status [NAME]", Short: "Inspect managed links", Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: providerCompletion(application)}
	cmd.PreRunE = func(_ *cobra.Command, _ []string) error {
		if format != "text" && format != "json" {
			return errors.New("invalid output format")
		}
		return nil
	}
	cmd.RunE = func(_ *cobra.Command, args []string) error {
		var name string
		if len(args) > 0 {
			name = args[0]
		}
		if verbose {
			return renderProviderInventory(application, name, format)
		}
		var rows, err = application.ReadProviders(name)
		if err != nil {
			return err
		}
		if format == "json" {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{"schema_version": 1, "providers": rows})
		}
		for _, s := range rows {
			fmt.Printf("provider=%s status=%s\n", s.Name, s.State)
		}
		return nil
	}
	cmd.Flags().StringVar(&format, "format", "text", "Output: text or json")
	cmd.Flags().BoolVar(&verbose, "verbose", false, "Include runtime, link counts and dangling entries")
	return cmd
}

// 상세 출력은 Runtime 요약 줄을 먼저 쓰고, 기본 상태 줄에 링크 건수를 붙인 뒤 끊어진 항목을 나열한다.
func renderProviderInventory(application core.Application, name, format string) error {
	var report, err = application.ReadProviderInventory(name)
	if err != nil {
		return err
	}
	if format == "json" {
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	var generation = report.Runtime.Generation
	if generation == "" {
		generation = "none"
	}
	fmt.Printf("runtime generation=%s capabilities=%d\n", generation, report.Runtime.Capabilities)
	for _, row := range report.Providers {
		fmt.Printf("provider=%s status=%s managed=%d unmanaged=%d dangling=%d\n",
			row.Name, row.State, row.Links.Managed, row.Links.Unmanaged, row.Links.Dangling)
		for _, entry := range row.Links.DanglingEntries {
			fmt.Printf("dangling provider=%s entry=%q target=%q\n", row.Name, entry.Name, entry.Target)
		}
	}
	return nil
}

func providerCompletion(application core.Application) func(*cobra.Command, []string, string) ([]string,
	cobra.ShellCompDirective,
) {
	return func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		names, err := application.ProviderNames()
		if err != nil {
			return nil, cobra.ShellCompDirectiveError
		}
		var matches []string
		for _, name := range names {
			if strings.HasPrefix(name, toComplete) {
				matches = append(matches, name)
			}
		}
		return matches, cobra.ShellCompDirectiveNoFileComp
	}
}
