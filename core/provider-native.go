package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

type NativeAdapter interface {
	Name() string
	Targets(NativeContext) ([]NativeTarget, error)
}

type NativeContext struct {
	Catalog       []byte
	ClaudeProject string
}

type NativeTarget struct {
	Kind, Path, File string
	Settings, MCP    map[string]json.RawMessage
	PublicEndpoints  []string
	Merge            func(NativeMerge, map[string]json.RawMessage) ([]byte, []string, error)
	LegacyApproval   func([]byte, string) (string, error)
}

type NativeMerge struct {
	Before       []byte
	Path, Legacy string
	Owned        bool
	PreviousMCP  map[string]json.RawMessage
	PreserveKey  func(string)
}

type NativeMCPConflict struct {
	Keys []string
}

func (e *NativeMCPConflict) Error() string {
	return "conflicting existing MCP server keys: " + strings.Join(e.Keys, ", ")
}

type nativeApproval struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	Settings string `json:"settings,omitempty"`
	MCP      string `json:"mcp,omitempty"`
	Legacy   string `json:"legacy_command,omitempty"`
}

type nativeBinding struct {
	name string
	NativeTarget
}

type providerSettingsResult struct {
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	Path          string   `json:"path,omitempty"`
	Profile       string   `json:"profile,omitempty"`
	Result        string   `json:"result"`
	Keys          []string `json:"keys,omitempty"`
	Backup        string   `json:"backup,omitempty"`
	Written       bool     `json:"written,omitempty"`
	Reason        string   `json:"reason,omitempty"`
	ConflictCode  string   `json:"conflict_code,omitempty"`
	ConflictKeys  []string `json:"conflict_keys,omitempty"`
	PreservedKeys []string `json:"preserved_keys,omitempty"`
}

const nativeSkippedConflict = "SKIPPED_CONFLICT"

func nativeBindings(c config, project string) ([]nativeBinding, error) {
	if len(c.native) == 0 {
		return nil, nil
	}
	data, err := readRegular(filepath.Join(c.repo, "provider/provider-catalog.json"))
	if err != nil {
		return nil, err
	}
	var catalog providerCatalog
	if json.Unmarshal(data, &catalog) != nil {
		return nil, errors.New("invalid provider catalog")
	}
	context := NativeContext{Catalog: data, ClaudeProject: project}
	var bindings []nativeBinding
	for _, row := range catalog.Providers {
		adapter := c.native[row.Name]
		if adapter == nil {
			continue
		}
		targets, err := adapter.Targets(context)
		if err != nil {
			return nil, fmt.Errorf("%s settings declaration: %w", row.Name, err)
		}
		for _, target := range targets {
			bindings = append(bindings, nativeBinding{row.Name, target})
		}
	}
	slices.SortStableFunc(bindings, func(a, b nativeBinding) int {
		return strings.Compare(a.name, b.name)
	})
	return bindings, nil
}

func nativeScope(data map[string]json.RawMessage, includeValues bool) string {
	if len(data) == 0 {
		return ""
	}
	if !includeValues {
		return hashBytes([]byte(strings.Join(nativeSettingKeys(data), "\n")))
	}
	canonical, _ := json.Marshal(data)
	return hashBytes(canonical)
}

func nativeKeys(data map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func nativeSettingKeys(data map[string]json.RawMessage) []string {
	var keys []string
	for key, raw := range data {
		var children map[string]json.RawMessage
		if json.Unmarshal(raw, &children) != nil || len(children) == 0 {
			keys = append(keys, key)
			continue
		}
		for _, child := range nativeSettingKeys(children) {
			keys = append(keys, key+"."+child)
		}
	}
	slices.Sort(keys)
	return keys
}

func nativeResult(binding nativeBinding, approval nativeApproval) providerSettingsResult {
	path := approval.Path
	if path == "" {
		path = binding.Path
	}
	row := providerSettingsResult{Name: binding.name, Kind: binding.Kind, Path: path}
	if binding.LegacyApproval != nil && path != "" {
		row.Profile = filepath.Dir(path)
	}
	return row
}

/*
현재 선언과 대상 파일을 Vault 쓰기 전에 비교한다.
같은 파일을 둘 이상의 어댑터가 쓰려는 계획은 적용 전에 거절한다.
차단된 대상이 하나라도 있으면 나머지 후보를 보존하고 실제 파일에는 쓰지 않는다.
*/
func planNativeSettings(c config, skip []string, deferMCPConflicts bool, claudeProject string) ([]nativePlan, error) {
	bindings, err := nativeBindings(c, claudeProject)
	if err != nil {
		return nil, err
	}
	approvals, err := readNativeApprovals(c, bindings)
	if err != nil {
		return nil, err
	}
	var plans []nativePlan
	var failures []error
	paths := make(map[string]bool)
	for _, binding := range bindings {
		plan, err := planNativeTarget(c, binding, approvals, skip, deferMCPConflicts)
		plan.targets = bindings
		path := plan.approval.Path
		if path != "" && paths[path] {
			err = errors.Join(err, errors.New("overlapping provider settings targets"))
		}
		if path != "" {
			paths[path] = true
		}
		if err != nil {
			plan.result.Result, plan.result.Reason = "BLOCKED", PublicError(err)
			failures = append(failures, fmt.Errorf("%s %s: %w", binding.name, binding.Kind, err))
		}
		plans = append(plans, plan)
	}
	return plans, errors.Join(failures...)
}

func planNativeTarget(
	c config, b nativeBinding, approvals []nativeApproval, skip []string, deferMCPConflicts bool,
) (nativePlan, error) {
	approval := findNativeApproval(approvals, b)
	if b.Path != "" && approval.Path != b.Path {
		approval = nativeApproval{Name: b.name, Kind: b.Kind, Path: b.Path}
	}
	result := nativeResult(b, approval)
	if slices.Contains(skip, b.name) {
		result.Result, result.Reason = "SKIPPED", "explicitly skipped"
		return nativePlan{result: result}, nil
	}
	if approval.Path == "" {
		result.Result, result.Reason = "SKIPPED", "no target path selected"
		return nativePlan{result: result}, nil
	}
	if len(b.Settings)+len(b.MCP) == 0 {
		result.Result, result.Reason = "SKIPPED", "no declared settings"
		return nativePlan{result: result}, nil
	}
	plan := nativePlan{result: result, approval: approval, approvals: approvals}
	if err := validateNativePath(c, approval.Path); err != nil {
		return plan, err
	}
	desired := make(map[string]json.RawMessage, len(b.Settings)+len(b.MCP))
	maps.Copy(desired, b.Settings)
	maps.Copy(desired, b.MCP)
	plan, err := plan.readAndMerge(c, b, desired)
	conflict, isMCPConflict := err.(*NativeMCPConflict)
	if !isMCPConflict {
		return plan, err
	}
	if !deferMCPConflicts {
		return plan, fmt.Errorf("%w. Run harness apply to preserve the MCP file and apply other targets", err)
	}
	if err := nativeWritable(filepath.Dir(approval.Path)); err != nil {
		return plan, err
	}
	/*
		정상 엔트리 충돌에서는 파일 전체를 보존한다.
		결과만 남겨 후보 파일이나 복구용 소유권 기록이 적용 단계에 전달되지 않게 한다.
	*/
	result.Result = nativeSkippedConflict
	result.Reason = "The existing MCP file was preserved in full"
	result.ConflictCode = "MCP_ENTRY_CONFLICT"
	result.ConflictKeys = conflict.Keys
	return nativePlan{result: result, approval: approval}, nil
}

func nativeResults(plans []nativePlan) []providerSettingsResult {
	rows := make([]providerSettingsResult, len(plans))
	for i, plan := range plans {
		rows[i] = plan.result
	}
	return rows
}

/*
대상별 파일 교체의 성공 여부를 각각 기록한다.
뒤쪽 파일의 실패도 보고하고 재시도는 이미 일치하는 파일을 그대로 둔다.
*/
func applyNativeSettings(c config, plans []nativePlan) error {
	var failures []error
	for i := range plans {
		if err := plans[i].apply(c); err != nil {
			row := &plans[i].result
			row.Result, row.Reason = "INCOMPLETE", PublicError(err)
			failures = append(failures, fmt.Errorf("%s %s: %w", row.Name, row.Kind, err))
		}
	}
	return errors.Join(failures...)
}
