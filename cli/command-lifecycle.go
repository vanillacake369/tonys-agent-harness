package cli

import (
	"errors"
	"github.com/spf13/cobra"
	"slices"
	"tonys-agent-harness/core"
)

func LifecycleCommands(application core.Application) []*cobra.Command {
	var path, apply bool
	edit := &cobra.Command{
		Use: "edit [kind/id]", Short: "Open the private workspace for editing", Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if path {
				if len(args) != 0 {
					return errors.New("--path does not accept a capability target")
				}
				return application.Unlock("--path")
			}
			return application.EditWorkspace(argFirst(args), apply)
		},
	}
	edit.Flags().BoolVar(&path, "path", false, "Print the workspace path for external editing")
	edit.Flags().BoolVar(&apply, "apply", false, "Save and deploy when the editor exits successfully")
	edit.MarkFlagsMutuallyExclusive("path", "apply")
	return []*cobra.Command{commandSetup(application), edit, commandApply(application), commandGraph(application)}
}

func formatValidate(value string, allowed ...string) error {
	if !slices.Contains(allowed, value) {
		return errors.New("invalid output format")
	}
	return nil
}

func argFirst(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

func commandApply(application core.Application) *cobra.Command {
	var req core.ReconcileRequest
	var format string
	var cmd = &cobra.Command{Use: "apply", Short: "Validate, save, and deploy", Args: cobra.NoArgs}
	cmd.PreRunE = func(_ *cobra.Command, _ []string) error { return formatValidate(format, "text", "json") }
	cmd.RunE = func(_ *cobra.Command, _ []string) error {
		req.JSON = format == "json"
		return application.Reconcile(req)
	}
	cmd.Flags().BoolVar(&req.Plan, "dry-run", false, "Preview without deployment")
	cmd.Flags().StringArrayVar(&req.SkipProviders, "skip-provider", nil, "Defer a provider with no runtime links")
	cmd.Flags().StringVar(&req.ClaudeProject, "claude-project", "", "Absolute Claude project path for this apply")
	cmd.Flags().BoolVar(&req.Verbose, "verbose", false, "Include provider collision details")
	cmd.Flags().StringVar(&format, "format", "text", "Output: text or json")
	return cmd
}

func commandGraph(application core.Application) *cobra.Command {
	var req core.GraphRequest
	var cmd = &cobra.Command{Use: "graph [kind/id]", Short: "Inspect the active runtime graph",
		Args: cobra.MaximumNArgs(1)}
	cmd.PreRunE = func(_ *cobra.Command, _ []string) error {
		if err := formatValidate(req.Format, "tree", "dot", "json"); err != nil {
			return err
		}
		if req.Depth < -1 {
			return errors.New("invalid depth")
		}
		return formatValidate(req.Relation, "", "requires", "hints")
	}
	cmd.RunE = func(c *cobra.Command, args []string) error {
		req.Target = argFirst(args)
		return application.Graph(req, c.OutOrStdout())
	}
	cmd.Flags().StringVar(&req.Format, "format", "tree", "Output: tree, dot or json")
	cmd.Flags().StringVar(&req.Relation, "relation", "", "Filter: requires or hints")
	cmd.Flags().BoolVar(&req.Reverse, "reverse", false, "Explore consumers")
	cmd.Flags().IntVar(&req.Depth, "depth", -1, "Traversal depth; -1 means unlimited")
	return cmd
}
