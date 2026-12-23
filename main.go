package main

import (
	"fmt"
	"github.com/spf13/cobra"
	"os"
	"syscall"
	"tonys-agent-harness/cli"
	"tonys-agent-harness/core"
	"tonys-agent-harness/provider"
)

func main() {
	syscall.Umask(0077)
	application := core.NewApplication(provider.NativeAdapters()...).WithVersion(cli.Version())
	commands := []*cobra.Command{
		cli.SourceCommand(application), cli.ProviderCommand(application), cli.SkillCommand(application),
		cli.VaultCommand(application),
	}
	commands = append(commands, cli.LifecycleCommands(application)...)
	code, err := cli.Run(application, commands, os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "BLOCKED:", core.PublicError(err))
	}
	os.Exit(code)
}
