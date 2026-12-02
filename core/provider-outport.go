package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

const claudeOwnerName = ".harness-claude-owner"
const claudeLockName = ".harness-settings.lock"

type claudeSelection struct {
	Profile string `json:"profile"`
	Legacy  string `json:"legacy_command,omitempty"`
}

type providerSettingsResult struct {
	Name     string   `json:"name"`
	Profile  string   `json:"profile,omitempty"`
	Result   string   `json:"result"`
	Keys     []string `json:"keys,omitempty"`
	Renderer string   `json:"renderer,omitempty"`
	Backup   string   `json:"backup,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

type claudeOutport struct {
	selection    claudeSelection
	owner        string
	root         os.FileInfo
	before       []byte
	after        []byte
	claim        bool
	copyRenderer bool
	renderer     claudeRenderer
	result       providerSettingsResult
}

func readClaudeSelection(c config) (claudeSelection, error) {
	path := filepath.Join(c.state, "claude-settings.json")
	data, err := optionalClaudeSettings(path)
	var selection claudeSelection
	if err != nil || data == nil {
		return selection, err
	}
	if err = json.Unmarshal(data, &selection); err != nil || !validClaudePath(selection.Profile) {
		return claudeSelection{}, errors.New("invalid Claude settings selection; run harness setup")
	}
	return selection, nil
}

func validClaudePath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/" &&
		!strings.ContainsAny(path, "\r\n")
}

func claudeOwner(c config) string {
	return hashBytes([]byte(c.repo+"\n"+c.state+"\n"+c.archive)) + "\n"
}

func claudeClaim(root, owner string) (bool, error) {
	before, err := optionalClaudeSettings(filepath.Join(root, claudeOwnerName))
	if err != nil {
		return false, err
	}
	if before == nil {
		return true, nil
	}
	if string(before) != owner {
		return false, errors.New("Claude profile is managed by another Harness state")
	}
	return false, nil
}

func chooseClaudeProfile(c config, root, legacy string) (claudeSelection, error) {
	if !validClaudePath(root) || inside(c.repo, root) || inside(c.state, root) || inside("/nix/store", root) {
		return claudeSelection{}, errors.New("unsafe Claude profile path")
	}
	if err := checkClaudeDirectories(root); err != nil {
		return claudeSelection{}, err
	}
	if _, err := claudeClaim(root, claudeOwner(c)); err != nil {
		return claudeSelection{}, err
	}
	selection := claudeSelection{Profile: root}
	settings, err := optionalClaudeSettings(filepath.Join(root, "settings.json"))
	if err != nil {
		return selection, err
	}
	line, err := currentClaudeStatusLine(settings)
	if err != nil {
		return selection, err
	}
	selection.Legacy, err = approvedClaudeCallback(line, legacy)
	return selection, err
}

func approvedClaudeCallback(line map[string]json.RawMessage, explicit string) (string, error) {
	path := explicit
	if path == "" {
		path, _ = os.Executable()
	}
	if !validClaudePath(path) {
		return "", errors.New("previous Harness executable must be an absolute clean path")
	}
	command := shellClaudePath(path) + " provider claude-statusline"
	if claudeCommandEquals(line, command) {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return command, nil
		}
	}
	if explicit != "" {
		return "", errors.New("previous executable does not match the configured Claude callback")
	}
	return "", nil
}

func shellClaudePath(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
}

func currentClaudeStatusLine(settings []byte) (map[string]json.RawMessage, error) {
	var document map[string]json.RawMessage
	if settings == nil {
		return nil, nil
	}
	if json.Unmarshal(settings, &document) != nil || document == nil {
		return nil, errors.New("Claude settings must be a valid JSON object")
	}
	raw, exists := document["statusLine"]
	if !exists {
		return nil, nil
	}
	var line map[string]json.RawMessage
	if json.Unmarshal(raw, &line) != nil || line == nil {
		return nil, errors.New("Claude statusLine must be a JSON object")
	}
	return line, nil
}

func claudeCommandEquals(line map[string]json.RawMessage, expected string) bool {
	var command, kind string
	return json.Unmarshal(line["type"], &kind) == nil && kind == "command" &&
		json.Unmarshal(line["command"], &command) == nil && command == expected
}

func claudeRendererPath(root, digest string) string {
	return filepath.Join(root, "harness", claudeRendererName, digest, claudeRendererName)
}

func managedClaudeCommand(p claudeOutport, line map[string]json.RawMessage) bool {
	if p.claim {
		return false
	}
	var command string
	if json.Unmarshal(line["command"], &command) != nil {
		return false
	}
	parent := filepath.Dir(claudeRendererPath(p.selection.Profile, ""))
	prefix := strings.TrimSuffix(shellClaudePath(parent), "'") + "/"
	suffix := "/" + claudeRendererName + "'"
	between, ok := strings.CutPrefix(command, prefix)
	digest, match := strings.CutSuffix(between, suffix)
	if !ok || !match || len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" {
		return false
	}
	path := claudeRendererPath(p.selection.Profile, digest)
	if !claudeCommandEquals(line, shellClaudePath(path)) ||
		checkClaudeProfileDirectories(p.selection.Profile, filepath.Dir(path)) != nil {
		return false
	}
	data, err := optionalClaudeSettings(path)
	if err != nil {
		return false
	}
	if data == nil {
		return true
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm() == 0700 &&
		fmt.Sprintf("%x", sha256.Sum256(data)) == digest
}

func planClaudeOutport(c config, skip []string) (claudeOutport, error) {
	selection, err := readClaudeSelection(c)
	if err != nil {
		return claudeOutport{result: providerSettingsResult{Name: "claude"}}, err
	}
	if selection.Profile == "" {
		return claudeOutport{}, nil
	}
	result := providerSettingsResult{Name: "claude", Profile: selection.Profile}
	if slices.Contains(skip, "claude") {
		result.Result = "SKIPPED"
		return claudeOutport{result: result}, nil
	}
	desired, err := readClaudeDeclarationAt(c.repo)
	if err != nil {
		return claudeOutport{result: result}, err
	}
	renderer, err := loadClaudeRenderer()
	if err != nil {
		return claudeOutport{result: result}, err
	}
	return calculateClaudeOutport(c, selection, renderer, desired)
}

func calculateClaudeOutport(c config, s claudeSelection, r claudeRenderer,
	desired map[string]json.RawMessage) (claudeOutport, error) {
	p := claudeOutport{selection: s, renderer: r, owner: claudeOwner(c),
		result: providerSettingsResult{Name: "claude", Profile: s.Profile}}
	root := s.Profile
	if err := checkClaudeDirectories(root); err != nil {
		return p, err
	}
	if err := checkClaudeLock(root); err != nil {
		return p, err
	}
	var err error
	p.root, err = os.Lstat(root)
	if err != nil && !os.IsNotExist(err) {
		return p, err
	}
	p.claim, err = claudeClaim(root, p.owner)
	if err != nil {
		return p, err
	}
	p.before, err = optionalClaudeSettings(filepath.Join(root, "settings.json"))
	if err != nil {
		return p, err
	}
	desired, err = p.settingsWithRenderer(desired)
	if err != nil {
		return p, err
	}
	p.after, p.result.Keys, err = planClaudeSettings(p.before, desired)
	if err != nil {
		return p, err
	}
	return p.checkWrites()
}

func (p *claudeOutport) settingsWithRenderer(desired map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	line, err := currentClaudeStatusLine(p.before)
	if err != nil {
		return nil, err
	}
	legacy := p.selection.Legacy != "" && claudeCommandEquals(line, p.selection.Legacy)
	if line != nil && !legacy && !managedClaudeCommand(*p, line) {
		return nil, errors.New("unmanaged Claude statusLine command; preserve it or remove it before applying")
	}
	status, err := json.Marshal(map[string]any{
		"type": "command", "command": shellClaudePath(claudeRendererPath(p.selection.Profile, p.renderer.digest)),
		"hideVimModeIndicator": true,
	})
	if err != nil {
		return nil, err
	}
	desired["statusLine"] = status
	return desired, nil
}

func (p claudeOutport) checkWrites() (claudeOutport, error) {
	p.result.Renderer = claudeRendererPath(p.selection.Profile, p.renderer.digest)
	var err error
	p.copyRenderer, err = checkClaudeRenderer(p.selection.Profile, p.result.Renderer, p.renderer.data)
	if err != nil {
		return p, err
	}
	p.result.Result = "UP_TO_DATE"
	if p.changed() {
		p.result.Result = "PLANNED"
		return p, errors.Join(claudeWritableAncestor(p.selection.Profile),
			claudeWritableAncestor(filepath.Dir(p.result.Renderer)))
	}
	return p, nil
}

func (p claudeOutport) changed() bool {
	return p.claim || p.copyRenderer || len(p.result.Keys) != 0
}

func checkClaudeRenderer(root, path string, expected []byte) (bool, error) {
	if err := checkClaudeProfileDirectories(root, filepath.Dir(path)); err != nil {
		return false, err
	}
	data, err := optionalClaudeSettings(path)
	if err != nil || data == nil {
		return data == nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(data, expected) || !info.Mode().IsRegular() || info.Mode().Perm() != 0700 {
		return false, errors.New("Claude renderer destination integrity or permissions conflict")
	}
	return false, nil
}

func checkClaudeProfileDirectories(root, target string) error {
	if err := checkClaudeDirectories(target); err != nil {
		return err
	}
	for dir := target; inside(root, dir); dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		stat := info.Sys().(*syscall.Stat_t)
		if !info.IsDir() || stat.Uid != uint32(os.Getuid()) || info.Mode().Perm()&0022 != 0 {
			return errors.New("unsafe writable or foreign-owned Claude renderer directory")
		}
	}
	return nil
}

func claudeWritableAncestor(dir string) error {
	for ; ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || syscall.Access(dir, 3) != nil {
			return errors.New("Claude profile or renderer directory is not writable")
		}
		return nil
	}
}

func checkClaudeLock(root string) error {
	info, err := os.Lstat(filepath.Join(root, claudeLockName))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || stat.Nlink != 1 || stat.Uid != uint32(os.Getuid()) {
		return errors.New("unsafe Claude profile lock")
	}
	return nil
}
