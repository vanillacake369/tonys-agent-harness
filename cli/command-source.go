package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/spf13/cobra"
	"os"
	"slices"
	"tonys-agent-harness/core"
)

func SourceCommand(application core.Application) *cobra.Command {
	var cmd = &cobra.Command{Use: "source", Short: "Inspect and pin Git sources", Args: cobra.NoArgs}
	cmd.AddCommand(commandSourceStatus(application), commandCache(application), commandSourceCheck(application),
		commandSourceDiff(application), commandSourceHistory(application), &cobra.Command{
			Use: "pin NAME FULL_SHA", Short: "Pin an explicitly reviewed Git commit", Args: cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				if args[1] == "" {
					return errors.New("full reviewed revision required")
				}
				if err := application.UpdateSource(args[0], args[1]); err != nil {
					return err
				}
				cmd.Println("Next: harness apply --dry-run")
				return nil
			},
		})
	return cmd
}

func commandCache(application core.Application) *cobra.Command {
	var cmd = &cobra.Command{Use: "cache", Short: "Manage immutable Source caches", Args: cobra.NoArgs}
	var plan bool
	var prune = &cobra.Command{Use: "prune", Short: "Remove unreferenced caches", Args: cobra.NoArgs}
	prune.RunE = func(_ *cobra.Command, _ []string) error {
		result, err := application.PruneSourceCache(plan)
		if err != nil {
			return err
		}
		outcome := "PRUNED"
		if plan {
			outcome = "PLANNED"
		}
		fmt.Printf("%s removed=%d bytes=%d\n", outcome, result.Removed, result.Bytes)
		return nil
	}
	prune.Flags().BoolVar(&plan, "dry-run", false, "Preview without deletion")
	cmd.AddCommand(prune)
	return cmd
}

func formatFlag(cmd *cobra.Command, format *string) {
	cmd.Flags().StringVar(format, "format", "text", "Output: text or json")
	cmd.PreRunE = func(_ *cobra.Command, _ []string) error { return formatValidate(*format, "text", "json") }
}

func commandSourceStatus(application core.Application) *cobra.Command {
	var format string
	var verbose bool
	var cmd = &cobra.Command{Use: "status [NAME]", Short: "Show current pins", Args: cobra.MaximumNArgs(1)}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if verbose {
			return sourceDetails(cmd, application, args, format)
		}
		var rows, err = application.ReadSources()
		if err != nil {
			return err
		}
		if len(args) > 0 {
			rows, err = sourceSelect(rows, args[0])
			if err != nil {
				return err
			}
		}
		if format == "json" {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{"schema_version": 1, "sources": rows})
		}
		for _, s := range rows {
			fmt.Printf("%s pinned=%t revision=%s\n", s.Name, s.Pinned, s.Revision)
		}
		return nil
	}
	formatFlag(cmd, &format)
	cmd.Flags().BoolVar(&verbose, "verbose", false, "Compare pins with the active runtime without network access")
	return cmd
}

func sourceSelect(rows []core.SourceStatus, name string) ([]core.SourceStatus, error) {
	for _, s := range rows {
		if s.Name == name {
			return []core.SourceStatus{s}, nil
		}
	}
	return nil, errors.New("unknown source")
}

func sourceDetails(cmd *cobra.Command, application core.Application, args []string, format string) error {
	report, err := application.ReadSourceDetails()
	if err != nil {
		return err
	}
	if len(args) > 0 {
		report.Sources = slices.DeleteFunc(report.Sources, func(row core.SourceDetail) bool {
			return row.Name != args[0]
		})
	}
	if len(args) > 0 && len(report.Sources) == 0 {
		return errors.New("unknown source")
	}
	if format == "json" {
		return WriteJSON(report)
	}
	return renderSourceDetails(cmd.OutOrStdout(), report)
}

func commandSourceCheck(application core.Application) *cobra.Command {
	var format string
	var all bool
	cmd := &cobra.Command{Use: "check [NAME]", Short: "Inspect remote candidates without changing pins",
		Args: cobra.MaximumNArgs(1)}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		// 빈 이름은 core에서 전체 조회를 뜻하므로 --all 없이 전달하지 않는다.
		name := argFirst(args)
		if all == (len(args) == 1) || !all && name == "" {
			return errors.New("choose either a source NAME or --all")
		}
		report, err := application.CheckSources(name)
		if len(report.Sources) == 0 && err != nil {
			return err
		}
		switch {
		case format == "json":
			return errors.Join(WriteJSON(report), err)
		case all:
			return errors.Join(renderSourceChecks(cmd.OutOrStdout(), report), err)
		case err != nil:
			return errors.New(report.Sources[0].Error)
		}
		row := report.Sources[0]
		_, err = fmt.Fprintf(cmd.OutOrStdout(),
			"Candidate (unreviewed): %s\nReview before: harness source pin %s %s\n", row.Remote, row.Name, row.Remote)
		return err
	}
	formatFlag(cmd, &format)
	cmd.Flags().BoolVar(&all, "all", false, "Check every registered source; exits 1 if any check fails")
	return cmd
}

func commandSourceDiff(application core.Application) *cobra.Command {
	var format string
	cmd := &cobra.Command{Use: "diff NAME FULL_SHA", Short: "Compare selected skills between the pin and a commit",
		Args: cobra.ExactArgs(2)}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		report, err := application.DiffSource(args[0], args[1])
		if err != nil {
			return err
		}
		if format == "json" {
			return WriteJSON(report)
		}
		return renderSourceDiff(cmd.OutOrStdout(), report)
	}
	formatFlag(cmd, &format)
	return cmd
}

func commandSourceHistory(application core.Application) *cobra.Command {
	var format string
	var verbose bool
	cmd := &cobra.Command{Use: "history NAME", Short: "List past pins and deployed selections",
		Args: cobra.ExactArgs(1)}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		report, err := application.ReadSourceHistory(args[0], verbose)
		if err != nil {
			return err
		}
		if format == "json" {
			return WriteJSON(report)
		}
		return renderSourceHistory(cmd.OutOrStdout(), report, verbose)
	}
	formatFlag(cmd, &format)
	cmd.Flags().BoolVar(&verbose, "verbose", false, "Include repository URLs and full registry entries")
	return cmd
}
