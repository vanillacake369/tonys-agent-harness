package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"tonys-agent-harness/core"
)

const legacyClaudeRenderer = "claude-statusline"
const maxLegacyClaudeRenderer = 128 << 20
const previousClaudeStatusLineDigest = "37a40b4e2f4fb23dea595b8c5d8e7cbea135afd9e7dcbebe34e20c1e9826c614"

func migrateClaudeStatusLine(before, desired json.RawMessage, change core.NativeMerge) (json.RawMessage, error) {
	want, err := parseSettingsObject(desired)
	if err != nil || len(want.members) != 2 {
		return nil, errors.New("invalid managed Claude statusLine")
	}
	defaults, err := parseSettingsObject(claudeDefaultSettings()["statusLine"])
	if err != nil || claudeCommand(want) == "" || claudeCommand(want) != claudeCommand(defaults) {
		return nil, errors.New("unsupported Claude statusLine declaration")
	}
	line, err := parseSettingsObject(before)
	if err != nil {
		return nil, errors.New("invalid Claude statusLine")
	}
	command := claudeCommand(line)
	if before == nil {
		return mergeClaudeObject(line, desired, false)
	}
	if strings.TrimSpace(command) == "" || strings.ContainsRune(command, 0) {
		return nil, errors.New("invalid Claude statusLine command")
	}
	if command == claudeCommand(want) || command == change.Legacy {
		return mergeClaudeObject(line, desired, false)
	}
	// 읽어 온 명령이 이전에 배포한 인라인 기본값과 정확히 일치할 때만 갱신한다.
	digest := sha256.Sum256([]byte(command))
	if hex.EncodeToString(digest[:]) == previousClaudeStatusLineDigest {
		return mergeClaudeObject(line, desired, false)
	}
	if !managedClaudeRenderer(change, command) {
		if change.PreserveKey != nil {
			change.PreserveKey("statusLine")
		}
		return before, nil
	}
	return mergeClaudeObject(line, desired, true)
}

func claudeLegacyApproval(before []byte, executable string) (string, error) {
	if executable == "" {
		return "", nil
	}
	if !validLegacyClaudePath(executable) {
		return "", errors.New("previous Harness executable must be an absolute clean path")
	}
	settings, err := parseSettingsObject(before)
	if err != nil {
		return "", err
	}
	line, err := parseSettingsObject(settings.get("statusLine"))
	if err != nil {
		return "", errors.New("invalid Claude statusLine")
	}
	command := quoteClaudePath(executable) + " provider claude-statusline"
	if claudeCommand(line) == command {
		info, err := os.Stat(executable)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return command, nil
		}
	}
	return "", errors.New("previous executable does not match the configured Claude callback")
}

func claudeCommand(line settingsObject) string {
	var kind, command string
	if json.Unmarshal(line.get("type"), &kind) != nil || kind != "command" ||
		json.Unmarshal(line.get("command"), &command) != nil {
		return ""
	}
	return command
}

func validLegacyClaudePath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/" &&
		!strings.ContainsAny(path, "\x00\r\n")
}

func quoteClaudePath(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
}

/*
이전 프로필 마커를 이미 확인한 경우에만 해시 경로의 콜백을 교체한다.
실행 파일이 사라졌거나 해시와 경로가 다르면 기존 설정을 보존한다.
*/
func managedClaudeRenderer(change core.NativeMerge, command string) bool {
	if !change.Owned || !validLegacyClaudePath(change.Path) || filepath.Base(change.Path) != "settings.json" {
		return false
	}
	root := filepath.Dir(change.Path)
	parent := filepath.Join(root, "harness", legacyClaudeRenderer)
	prefix := strings.TrimSuffix(quoteClaudePath(parent), "'") + "/"
	rest, ok := strings.CutPrefix(command, prefix)
	digest, match := strings.CutSuffix(rest, "/"+legacyClaudeRenderer+"'")
	if !ok || !match || len(digest) != sha256.Size*2 || strings.Trim(digest, "0123456789abcdef") != "" {
		return false
	}
	path := filepath.Join(parent, digest, legacyClaudeRenderer)
	if command != quoteClaudePath(path) || !safeLegacyClaudeDirectories(root, filepath.Dir(path)) {
		return false
	}
	return verifyLegacyClaudeDigest(path, digest)
}

func safeLegacyClaudeDirectories(root, target string) bool {
	real, err := filepath.EvalSymlinks(target)
	if err != nil || real != target {
		return false
	}
	for dir := target; ; dir = filepath.Dir(dir) {
		stat, err := os.Lstat(dir)
		if err != nil || !stat.IsDir() || stat.Mode().Perm()&0022 != 0 ||
			stat.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
			return false
		}
		if dir == root {
			return true
		}
	}
}

func verifyLegacyClaudeDigest(path, digest string) bool {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !safeLegacyClaudeFile(info) {
		return false
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, maxLegacyClaudeRenderer+1))
	if err != nil || n != info.Size() || hex.EncodeToString(hash.Sum(nil)) != digest {
		return false
	}
	after, err := os.Lstat(path)
	return err == nil && os.SameFile(info, after) && safeLegacyClaudeFile(after)
}

func safeLegacyClaudeFile(info os.FileInfo) bool {
	stat := info.Sys().(*syscall.Stat_t)
	return info.Mode() == 0700 && stat.Uid == uint32(os.Getuid()) && stat.Nlink == 1 &&
		info.Size() <= maxLegacyClaudeRenderer
}
