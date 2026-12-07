package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

const nativeApprovalFile = "provider-settings.json"

type SetupNativeTarget struct {
	Name, Kind, Path string
	CurrentPath      string
	SettingsKeys     []string
	MCPKeys          []string
	PublicEndpoints  []string
	settingsContent  string
	mcpContent       string
	CurrentSettings  bool
	CurrentMCP       bool
	RetiredSettings  bool
	RetiredMCP       bool
}

type SetupNativeChoice struct {
	Name, Kind, Scope string
	Enable            bool
}

func readNativeApprovals(c config, bindings []nativeBinding) ([]nativeApproval, error) {
	if len(c.native) == 0 {
		return nil, nil
	}
	data, err := readNativeFile(filepath.Join(c.state, nativeApprovalFile))
	if err != nil {
		return nil, err
	}
	if data == nil {
		return legacyNativeApprovals(c, bindings)
	}
	var rows []nativeApproval
	if err = json.Unmarshal(data, &rows); err != nil || rows == nil {
		return nil, errors.New("invalid provider settings approval")
	}
	paths, ids := make(map[string]bool), make(map[string]bool)
	for _, row := range rows {
		id := row.Name + "/" + row.Kind
		if paths[row.Path] || ids[id] || row.Settings == "" && row.MCP == "" {
			return nil, errors.New("invalid or overlapping provider settings approvals")
		}
		if err = validateNativePath(c, row.Path); err != nil {
			return nil, err
		}
		paths[row.Path], ids[id] = true, true
	}
	for _, binding := range bindings {
		row := findNativeApproval(rows, binding)
		if row.Path != "" && filepath.Base(row.Path) != binding.File {
			return nil, errors.New("provider settings approval has an unexpected file name")
		}
	}
	return rows, nil
}

/*
이전 Claude 프로필의 승인 범위만 이어받는다.
새 승인 파일이 생기면 빈 목록도 명시적 해제로 해석해 구 선택을 다시 활성화하지 않는다.
*/
func legacyNativeApprovals(c config, bindings []nativeBinding) ([]nativeApproval, error) {
	for _, b := range bindings {
		if b.LegacyApproval == nil {
			continue
		}
		data, err := readNativeFile(filepath.Join(c.state, "claude-settings.json"))
		if err != nil || data == nil {
			return nil, err
		}
		var old struct {
			Profile string `json:"profile"`
			Legacy  string `json:"legacy_command"`
		}
		if json.Unmarshal(data, &old) != nil || !validNativePath(old.Profile) {
			return nil, errors.New("invalid legacy Claude settings approval; run harness setup")
		}
		path := filepath.Join(old.Profile, b.File)
		if err = validateNativePath(c, path); err != nil {
			return nil, err
		}
		return []nativeApproval{{Name: b.name, Kind: b.Kind, Path: path, Legacy: old.Legacy,
			Settings: legacyClaudeScope(b.Settings)}}, nil
	}
	return nil, nil
}

func legacyClaudeScope(settings map[string]json.RawMessage) string {
	previous := []string{"editorMode", "spinnerTipsEnabled", "statusLine.command", "statusLine.type",
		"vimInsertModeRemaps.jj"}
	for _, key := range nativeSettingKeys(settings) {
		if !slices.Contains(previous, key) {
			return hashBytes([]byte(strings.Join(previous, "\n")))
		}
	}
	return nativeScope(settings, false)
}

func findNativeApproval(rows []nativeApproval, b nativeBinding) nativeApproval {
	for _, row := range rows {
		if row.Name == b.name && row.Kind == b.Kind {
			return row
		}
	}
	return nativeApproval{Name: b.name, Kind: b.Kind}
}

type setupNativeState struct {
	bindings []nativeBinding
	rows     []nativeApproval
	targets  []SetupNativeTarget
}

func describeNativeSetup(c config, project string) (setupNativeState, error) {
	bindings, err := nativeBindings(c, project)
	if err != nil {
		return setupNativeState{}, err
	}
	rows, err := readNativeApprovals(c, bindings)
	if err != nil {
		return setupNativeState{}, err
	}
	state := setupNativeState{bindings: bindings, rows: rows}
	for _, b := range bindings {
		row := findNativeApproval(rows, b)
		path := b.Path
		if path == "" {
			path = row.Path
		}
		if path == "" {
			continue
		}
		state.targets = append(state.targets, SetupNativeTarget{
			Name: b.name, Kind: b.Kind, Path: path, CurrentPath: row.Path,
			SettingsKeys: nativeSettingKeys(b.Settings), MCPKeys: nativeKeys(b.MCP), PublicEndpoints: b.PublicEndpoints,
			settingsContent: nativeScope(b.Settings, true), mcpContent: nativeScope(b.MCP, true),
			CurrentSettings: row.Path == path && row.Settings == nativeScope(b.Settings, false) && row.Settings != "",
			CurrentMCP:      row.Path == path && row.MCP == nativeScope(b.MCP, true) && row.MCP != "",
			RetiredSettings: row.Settings != "" && len(b.Settings) == 0,
			RetiredMCP:      row.MCP != "" && len(b.MCP) == 0,
		})
	}
	return state, nil
}

func nextNativeApprovals(c config, req SetupRequest, current setupNativeState) ([]nativeApproval, error) {
	bindings := current.bindings
	rows := slices.Clone(current.rows)
	legacyHandled := false
	for _, choice := range req.Native {
		i := slices.IndexFunc(bindings, func(b nativeBinding) bool {
			return b.name == choice.Name && b.Kind == choice.Kind
		})
		if i < 0 {
			return nil, errors.New("unknown provider settings approval target")
		}
		b := bindings[i]
		row, err := updateNativeApproval(c, b, choice, rows, req.ClaudeLegacy)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", b.name, b.Kind, err)
		}
		rows = slices.DeleteFunc(rows, func(a nativeApproval) bool { return a.Name == b.name && a.Kind == b.Kind })
		if row.Path != "" && (row.Settings != "" || row.MCP != "") {
			rows = append(rows, row)
		}
		legacyHandled = legacyHandled || b.LegacyApproval != nil && choice.Enable && choice.Scope == "settings"
	}
	if req.ClaudeLegacy != "" && !legacyHandled {
		return nil, errors.New("--claude-legacy-harness requires approval of the Claude settings target")
	}
	slices.SortFunc(rows, func(a, b nativeApproval) int {
		return strings.Compare(a.Name+"/"+a.Kind, b.Name+"/"+b.Kind)
	})
	return rows, nil
}

func updateNativeApproval(c config, b nativeBinding, choice SetupNativeChoice, rows []nativeApproval,
	executable string) (nativeApproval, error) {
	row := findNativeApproval(rows, b)
	switch choice.Scope {
	case "settings":
		row.Settings = ""
	case "mcp":
		row.MCP = ""
	default:
		return row, errors.New("unknown approval scope")
	}
	if !choice.Enable {
		return row, nil
	}
	path := b.Path
	if path == "" {
		path = row.Path
	}
	if err := validateNativePath(c, path); err != nil {
		return row, err
	}
	for _, other := range rows {
		if other.Path == path && (other.Name != b.name || other.Kind != b.Kind) {
			return row, errors.New("path is already approved for a different provider target")
		}
	}
	if row.Path != path {
		row = nativeApproval{Name: b.name, Kind: b.Kind, Path: path}
	}
	switch choice.Scope {
	case "settings":
		row.Settings = nativeScope(b.Settings, false)
	case "mcp":
		row.MCP = nativeScope(b.MCP, true)
	}
	if row.Settings == "" && row.MCP == "" {
		return row, errors.New("empty approval scope")
	}
	directory, err := nativeDirectory(filepath.Dir(path))
	if err != nil {
		return row, err
	}
	if b.File == ".mcp.json" && directory == nil {
		return row, errors.New("Claude project directory must already exist")
	}
	if b.LegacyApproval != nil && choice.Scope == "settings" && executable != "" {
		before, err := readNativeFile(path)
		if err != nil {
			return row, err
		}
		row.Legacy, err = b.LegacyApproval(before, executable)
		if err != nil {
			return row, err
		}
	}
	return row, nil
}

func writeNativeApprovals(c config, rows []nativeApproval) error {
	if rows == nil {
		rows = []nativeApproval{}
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(c.state, nativeApprovalFile), append(data, '\n'))
}

func validNativePath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/" &&
		!strings.ContainsAny(path, "\x00\r\n")
}

func validateNativePath(c config, path string) error {
	if !validNativePath(path) || inside(c.repo, path) || inside(c.state, path) ||
		inside("/nix/store", path) || path == c.archive || path == c.key {
		return errors.New("unsafe provider settings path")
	}
	return nil
}
