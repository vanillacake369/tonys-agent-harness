package ops

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestReleaseContract(t *testing.T) {
	version, err := os.ReadFile("../cli/version.txt")
	must(t, err)
	if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+\n?$`).Match(version) {
		t.Fatalf("unexpected release version %q", version)
	}

	flake, err := os.ReadFile("../flake.nix")
	must(t, err)
	var sharedVersion = `nixpkgs.lib.removeSuffix "\n" (builtins.readFile ./cli/version.txt)`
	if !strings.Contains(string(flake), sharedVersion) {
		t.Fatal("flake must read the shared release version")
	}
	if !strings.Contains(string(flake), "application = self.packages.${system}.default;") {
		t.Fatal("flake check must use the application facade name")
	}

	workflow, err := os.ReadFile("../.github/workflows/release.yml")
	must(t, err)
	for _, contract := range []string{"tags:", "v*", "just verify", "just release", "gh release create"} {
		if !strings.Contains(string(workflow), contract) {
			t.Errorf("release workflow missing %q", contract)
		}
	}
	for _, contract := range []string{
		"permissions:\n  contents: read", "publish:\n    needs: build", "permissions:\n      contents: write",
	} {
		if !strings.Contains(string(workflow), contract) {
			t.Errorf("release workflow does not isolate publish permission: missing %q", contract)
		}
	}

	script, err := os.ReadFile("build-release.sh")
	must(t, err)
	var portableChecksums = `(cd dist && sha256sum *.tar.gz >checksums.txt)`
	if !strings.Contains(string(script), portableChecksums) {
		t.Fatal("release checksums must use asset basenames")
	}
}

func TestReleaseArchivesContainOneExecutable(t *testing.T) {
	repo, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	for _, name := range []string{"cli", "ops", "tools"} {
		must(t, os.Mkdir(filepath.Join(repo, name), 0700))
	}
	builder, err := os.ReadFile("build-release.sh")
	must(t, err)
	must(t, os.WriteFile(filepath.Join(repo, "ops/build-release.sh"), builder, 0600))
	must(t, os.WriteFile(filepath.Join(repo, "cli/version.txt"), []byte("1.2.3\n"), 0600))
	for _, name := range []string{"README.md", "LICENSE"} {
		must(t, os.WriteFile(filepath.Join(repo, name), []byte("release fixture\n"), 0600))
	}
	// 네 플랫폼의 패키징 경로를 실행한다. Go 컴파일 대신 대상별 합성 실행 파일을 쓴다.
	goTool := `#!/bin/sh
set -eu
[ "$1" = build ] && [ "$CGO_ENABLED" = 0 ]
while [ "$1" != -o ]; do shift; done
printf '#!/bin/sh\n# %s-%s\n' "$GOOS" "$GOARCH" > "$2"
chmod 0755 "$2"
`
	must(t, os.WriteFile(filepath.Join(repo, "tools/go"), []byte(goTool), 0700))
	cmd := exec.Command("bash", filepath.Join(repo, "ops/build-release.sh"))
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(repo, "tools")+string(os.PathListSeparator)+os.Getenv("PATH"))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build release: %v\n%s", err, output)
	}

	for _, target := range []string{"linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64"} {
		t.Run(target, func(t *testing.T) {
			name := "tonys-agent-harness-1.2.3-" + target
			file, err := os.Open(filepath.Join(repo, "dist", name+".tar.gz"))
			must(t, err)
			defer file.Close()
			payload, err := gzip.NewReader(file)
			must(t, err)
			defer payload.Close()
			entries := tar.NewReader(payload)
			var members []string
			for {
				entry, err := entries.Next()
				if err == io.EOF {
					break
				}
				must(t, err)
				if entry.Typeflag == tar.TypeDir && entry.Name == name+"/" {
					continue
				}
				members = append(members, entry.Name)
				if entry.Name == name+"/harness" {
					if entry.Typeflag != tar.TypeReg || entry.Mode&0111 == 0 {
						t.Fatal("harness is not an executable")
					}
					body, err := io.ReadAll(entries)
					must(t, err)
					if !strings.Contains(string(body), "# "+target+"\n") {
						t.Fatal("harness was built for the wrong target")
					}
				}
			}
			slices.Sort(members)
			if !slices.Equal(members, []string{name + "/LICENSE", name + "/README.md", name + "/harness"}) {
				t.Errorf("unexpected archive members: %v", members)
			}
		})
	}
	cmd = exec.Command("sha256sum", "--check", "checksums.txt")
	cmd.Dir = filepath.Join(repo, "dist")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("verify release checksums: %v\n%s", err, output)
	}
}
