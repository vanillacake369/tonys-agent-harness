package ops

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeCreate(t *testing.T) {
	// 로컬 main 브랜치가 있는 기본 체크아웃을 준비한다.
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	parent := filepath.Join(root, "project")
	main := filepath.Join(parent, "main")
	must(t, os.MkdirAll(main, 0700))
	git := func(t *testing.T, dir string, args ...string) string {
		t.Helper()
		flags := []string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false"}
		cmd := exec.Command("git", append(flags, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(t, main, "init", "-b", "main")
	must(t, os.Mkdir(filepath.Join(main, "ops"), 0700))
	script := filepath.Join(main, "ops", "worktree-create.sh")
	code, err := os.ReadFile("worktree-create.sh")
	must(t, err)
	must(t, os.WriteFile(script, code, 0600))
	file := filepath.Join(main, "tracked")
	must(t, os.WriteFile(file, []byte("main\n"), 0600))
	git(t, main, "add", ".")
	git(t, main, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "main")
	base := git(t, main, "rev-parse", "main")
	create := func(script, name string) (string, error) {
		out, err := exec.Command("sh", script, name).Output()
		return strings.TrimSpace(string(out)), err
	}

	t.Run("from a primary checkout", func(t *testing.T) {
		// 기본 체크아웃의 추적 파일에 커밋하지 않은 수정 내용을 준비한다.
		must(t, os.WriteFile(file, []byte("working edit\n"), 0600))
		want := filepath.Join(parent, "first")

		// 같은 부모 아래에 작업 트리를 만든다.
		got, err := create(script, "first")

		// 새 브랜치는 main에서 시작하고 기본 체크아웃의 수정 내용을 보존한다.
		must(t, err)
		if got != want {
			t.Fatalf("returned %q, want %q", got, want)
		}
		if git(t, got, "branch", "--show-current") != "codex/first" || git(t, got, "rev-parse", "HEAD") != base {
			t.Fatal("worktree has the wrong branch or base")
		}
		data, err := os.ReadFile(file)
		must(t, err)
		if string(data) != "working edit\n" {
			t.Fatal("main worktree edit was changed")
		}
	})

	t.Run("from a linked worktree", func(t *testing.T) {
		// 이미 연결된 작업 트리를 준비한다.
		linked := filepath.Join(parent, "origin")
		git(t, main, "worktree", "add", "-b", "codex/origin", linked, "main")
		want := filepath.Join(parent, "second")

		// 연결된 작업 트리에서 도구를 실행한다.
		got, err := create(filepath.Join(linked, "ops", "worktree-create.sh"), "second")

		// 기본 체크아웃과 같은 부모 아래에 새 작업 트리를 만든다.
		must(t, err)
		if got != want {
			t.Fatalf("returned %q, want %q", got, want)
		}
	})

	for _, tc := range []struct {
		caseName, name string
		prepare        func(*testing.T, string)
		wantExists     bool
	}{
		{
			caseName: "existing worktree", name: "registered", wantExists: true,
			prepare: func(t *testing.T, path string) {
				git(t, main, "worktree", "add", "-b", "codex/registered", path, "main")
			},
		},
		{caseName: "path outside sibling directory", name: "../escape"},
		{
			caseName: "occupied directory", name: "occupied", wantExists: true,
			prepare: func(t *testing.T, path string) { must(t, os.Mkdir(path, 0700)) },
		},
		{
			caseName: "symbolic link", name: "linked", wantExists: true,
			prepare: func(t *testing.T, path string) {
				must(t, os.Symlink(filepath.Join(parent, "missing"), path))
			},
		},
		{
			caseName: "existing branch", name: "taken",
			prepare: func(t *testing.T, _ string) { git(t, main, "branch", "codex/taken", "main") },
		},
	} {
		t.Run(tc.caseName, func(t *testing.T) {
			// 이 사례에 필요한 경로 또는 브랜치 조건을 준비한다.
			target := filepath.Join(parent, tc.name)
			if tc.prepare != nil {
				tc.prepare(t, target)
			}

			// 작업 트리 생성을 시도한다.
			_, err := create(script, tc.name)

			// 생성이 실패하며 대상 경로는 검사 전 상태를 유지한다.
			if err == nil {
				t.Fatalf("worktree %q unexpectedly created", tc.name)
			}
			_, statErr := os.Lstat(target)
			if tc.wantExists && statErr != nil || !tc.wantExists && !os.IsNotExist(statErr) {
				t.Fatalf("rejected creation changed the destination: %v", statErr)
			}
		})
	}
}
