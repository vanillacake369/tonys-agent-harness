package cli

import (
	"strings"
	"testing"
	"tonys-agent-harness/core"
)

func TestSourceCachePruneRoute(t *testing.T) {
	cmd := SourceCommand(core.NewApplication())
	if cmd.RunE != nil {
		t.Fatal("source group duplicated the explicit status command")
	}
	found, _, err := cmd.Find([]string{"cache", "prune"})
	if err != nil || found == cmd {
		t.Fatalf("missing source cache prune route: %v", err)
	}
	if found.Flag("dry-run") == nil {
		t.Fatal("source cache prune has no dry-run flag")
	}
}

func TestSourceCheckRequiresExplicitScope(t *testing.T) {
	for _, args := range [][]string{{"check"}, {"check", ""}, {"check", "fixture", "--all"}, {"check", "", "--all"}} {
		cmd := SourceCommand(core.NewApplication())
		cmd.SetArgs(args)
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "NAME or --all") {
			t.Fatalf("%q = %v", args, err)
		}
	}
}
