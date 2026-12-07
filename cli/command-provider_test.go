package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"tonys-agent-harness/core"

	"github.com/spf13/cobra"
)

func TestProviderCompletionReadsCatalog(t *testing.T) {
	repo := t.TempDir()
	mustProviderTest(t, os.MkdirAll(filepath.Join(repo, "core"), 0700))
	mustProviderTest(t, os.MkdirAll(filepath.Join(repo, "provider"), 0700))
	mustProviderTest(t, os.WriteFile(filepath.Join(repo, "core/environment-public.txt"), []byte("fixture\n"), 0600))
	catalog := `{"providers":[
  {"name":"alpha","skills_path":".alpha/skills","default":true},
  {"name":"beta","skills_path":".beta/skills"}
]}`
	mustProviderTest(t, os.WriteFile(filepath.Join(repo, "provider/provider-catalog.json"), []byte(catalog), 0600))
	t.Setenv("HARNESS_REPO", repo)

	names, directive := providerCompletion(core.NewApplication())(&cobra.Command{}, nil, "b")
	if directive != cobra.ShellCompDirectiveNoFileComp || strings.Join(names, ",") != "beta" {
		t.Fatalf("unexpected completion: %v directive=%d", names, directive)
	}
}

func TestProviderGroupRequiresExplicitStatusCommand(t *testing.T) {
	if ProviderCommand(core.NewApplication()).RunE != nil {
		t.Fatal("provider group duplicated the explicit status command")
	}
}

func mustProviderTest(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestProviderOnlyRegistersLinkCommands(t *testing.T) {
	var names []string
	for _, command := range ProviderCommand(core.NewApplication()).Commands() {
		names = append(names, command.Name())
	}
	if got := strings.Join(names, ","); got != "connect,disconnect,status" {
		t.Fatalf("unexpected provider subcommands: %s", got)
	}
}

func TestProviderRejectsUnknownCommands(t *testing.T) {
	root := &cobra.Command{Use: "harness", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(ProviderCommand(core.NewApplication()))
	root.SetArgs([]string{"provider", "claude-statusline"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("unregistered provider subcommand was accepted: %v", err)
	}
}
