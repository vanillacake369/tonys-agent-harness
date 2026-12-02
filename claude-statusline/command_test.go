package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStandaloneStatusLine(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "statusline")
	build := exec.Command("go", "build", "-mod=readonly", "-o", binary, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build executable: %v\n%s", err, output)
	}
	for _, fixture := range []struct {
		name, input, output string
		exit                int
	}{
		{"session", `{"model":{"id":"Sonnet\u001b"},"context_window":{"used_percentage":0}}`, "Sonnet  ·  ctx 0%\n", 0},
		{"startup", `{"context_window":{"used_percentage":null}}`, "Claude  ·  ctx --\n", 0},
		{"null", "null", "", 1},
		{"invalid", "{", "", 1},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			cmd := exec.Command(binary)
			cmd.Env = []string{"HOME=" + root, "PATH=" + root, "HARNESS_REPO=" + filepath.Join(root, "missing")}
			cmd.Stdin = strings.NewReader(fixture.input)
			output, err := cmd.Output()
			exit := 0
			if failed, ok := err.(*exec.ExitError); ok {
				exit = failed.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if string(output) != fixture.output || exit != fixture.exit {
				t.Fatalf("output=%q exit=%d", output, exit)
			}
		})
	}

	repo := filepath.Join(root, "git-fixture")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "--template=", "-b", "review", repo},
		{"-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
			"commit", "-qm", "fixture", "--allow-empty"},
	} {
		cmd := exec.Command(git, args...)
		cmd.Env = []string{"HOME=" + root, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git setup: %v %s", err, output)
		}
	}
	checkWorkspace := func(path, expected string) {
		t.Helper()
		input, _ := json.Marshal(map[string]any{"cwd": repo})
		cmd := exec.Command(binary)
		cmd.Env = []string{"HOME=" + root, "PATH=" + path}
		cmd.Stdin = strings.NewReader(string(input))
		if output, err := cmd.Output(); err != nil || string(output) != "Claude  ·  ctx --\n"+expected+"\n" {
			t.Fatalf("workspace status %q: %v", output, err)
		}
	}
	checkWorkspace(filepath.Dir(git), "git-fixture  ·  git review")
	if output, err := exec.Command(git, "-C", repo, "checkout", "--quiet", "--detach").CombinedOutput(); err != nil {
		t.Fatalf("git detach: %v %s", err, output)
	}
	checkWorkspace(filepath.Dir(git), "git-fixture  ·  git detached")
	checkWorkspace(root, "git-fixture")
	if err := os.WriteFile(filepath.Join(root, "git"), []byte("#!/bin/sh\nexec /bin/sleep 10\n"), 0700); err != nil {
		t.Fatal(err)
	}
	checkWorkspace(root, "git-fixture")
}
