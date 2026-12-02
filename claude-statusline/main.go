package main

import (
	"fmt"
	"os"
	"tonys-agent-harness/statusline"
)

func main() {
	if err := statusline.Render(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
