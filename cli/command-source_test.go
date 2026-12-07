package cli

import (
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
