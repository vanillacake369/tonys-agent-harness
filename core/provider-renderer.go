package core

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

const claudeRendererName = "claude-statusline"
const rendererBindingPrefix = "harness-statusline-sha256="

// 릴리스와 Nix 빌드는 동봉된 실행 파일의 해시를 여기에 기록한다.
var rendererPackageBinding string

type claudeRenderer struct {
	digest string
	data   []byte
}

func loadClaudeRenderer() (claudeRenderer, error) {
	executable, err := os.Executable()
	if err != nil {
		return claudeRenderer{}, err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return claudeRenderer{}, err
	}
	return packagedClaudeRenderer(executable, rendererPackageBinding)
}

func packagedClaudeRenderer(executable, binding string) (claudeRenderer, error) {
	digest, ok := strings.CutPrefix(binding, rendererBindingPrefix)
	decoded, err := hex.DecodeString(digest)
	if !ok || err != nil || len(decoded) != sha256.Size || digest != strings.ToLower(digest) {
		return claudeRenderer{}, errors.New("Harness installation has no bound Claude statusline renderer")
	}
	path := filepath.Join(filepath.Dir(executable), ".harness-assets", digest, claudeRendererName)
	if err := checkClaudeDirectories(filepath.Dir(path)); err != nil {
		return claudeRenderer{}, fmt.Errorf("Claude renderer package path: %w", err)
	}
	data, err := readPackageAsset(path)
	if err != nil {
		return claudeRenderer{}, fmt.Errorf("read packaged Claude renderer: %w", err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != digest || !isNativeRenderer(data) {
		return claudeRenderer{}, errors.New("packaged Claude renderer digest or platform mismatch")
	}
	return claudeRenderer{digest: digest, data: data}, nil
}

// Nix store deduplication can give an immutable package asset more than one hard link.
func readPackageAsset(path string) ([]byte, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0100 == 0 || info.Size() > maxArchive {
		return nil, errors.New("unsafe package asset")
	}
	return io.ReadAll(io.LimitReader(f, maxArchive+1))
}

func isNativeRenderer(data []byte) bool {
	arm := runtime.GOARCH == "arm64"
	switch runtime.GOOS {
	case "darwin":
		file, err := macho.NewFile(bytes.NewReader(data))
		return err == nil && file.Type == macho.TypeExec &&
			(arm && file.Cpu == macho.CpuArm64 || runtime.GOARCH == "amd64" && file.Cpu == macho.CpuAmd64)
	case "linux":
		file, err := elf.NewFile(bytes.NewReader(data))
		return err == nil && (file.Type == elf.ET_EXEC || file.Type == elf.ET_DYN) &&
			(arm && file.Machine == elf.EM_AARCH64 || runtime.GOARCH == "amd64" && file.Machine == elf.EM_X86_64)
	}
	return false
}

// 없는 경로도 부모까지 확인해 이후 mkdir가 심볼릭 링크를 따라가지 않게 한다.
func checkClaudeDirectories(path string) error {
	for dir := path; ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err == nil && !info.IsDir() {
			return fmt.Errorf("unsafe directory: %s", dir)
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if dir == filepath.Dir(dir) {
			return nil
		}
	}
}
