package core

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestPackagedRendererVerifiesExecutablePair(t *testing.T) {
	executable, err := os.Executable()
	must(t, err)
	data, err := os.ReadFile(executable)
	must(t, err)
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	assetDir := filepath.Join(dir, ".harness-assets", digest)
	must(t, os.MkdirAll(assetDir, 0700))
	asset := filepath.Join(assetDir, "claude-statusline")
	binding := "harness-statusline-sha256=" + digest
	_, err = packagedClaudeRenderer(filepath.Join(dir, "harness"), binding)
	if err == nil {
		t.Fatal("missing package asset accepted")
	}
	must(t, os.WriteFile(asset, data, 0700))
	for _, name := range []string{"harness", ".harness-wrapped"} {
		got, err := packagedClaudeRenderer(filepath.Join(dir, name), binding)
		must(t, err)
		if got.digest != digest || len(got.data) != len(data) {
			t.Fatal("installed artifact was not selected")
		}
	}
	must(t, os.WriteFile(asset, []byte("corrupted"), 0700))
	if _, err := packagedClaudeRenderer(filepath.Join(dir, "harness"), binding); err == nil {
		t.Fatal("unmatched package asset accepted")
	}
	must(t, os.Remove(asset))
	must(t, os.Symlink(executable, asset))
	if _, err := packagedClaudeRenderer(filepath.Join(dir, "harness"), binding); err == nil {
		t.Fatal("symlink package asset accepted")
	}
}
