package core

import (
	"encoding/json"
	"errors"
	"fmt"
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
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Path    string   `json:"path,omitempty"`
	Profile string   `json:"profile,omitempty"`
	Result  string   `json:"result"`
	Keys    []string `json:"keys,omitempty"`
	Backup  string   `json:"backup,omitempty"`
	Written bool     `json:"written,omitempty"`
	Reason  string   `json:"reason,omitempty"`
}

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

func (b nativeBinding) desired(a nativeApproval) (map[string]json.RawMessage, error) {
	data := make(map[string]json.RawMessage)
	if a.Settings != "" && a.Settings != nativeScope(b.Settings, false) ||
		a.MCP != "" && a.MCP != nativeScope(b.MCP, true) {
		return nil, errors.New("approved settings scope changed; run harness setup")
	}
	if a.Settings != "" {
		for key, value := range b.Settings {
			data[key] = value
		}
	}
	if a.MCP != "" {
		for key, value := range b.MCP {
			data[key] = value
		}
	}
	return data, nil
}

/*
모든 승인 대상을 Vault 쓰기 전에 계산한다.
차단된 대상이 하나라도 있으면 나머지 후보를 보존하고 실제 파일에는 쓰지 않는다.
*/
func planNativeSettings(c config, skip []string) ([]nativePlan, error) {
	bindings, err := nativeBindings(c, "")
	if err != nil {
		return nil, err
	}
	approvals, err := readNativeApprovals(c, bindings)
	if err != nil {
		return nil, err
	}
	var plans []nativePlan
	var failures []error
	for _, binding := range bindings {
		plan, err := planNativeTarget(c, binding, approvals, skip)
		if err != nil {
			plan.result.Result, plan.result.Reason = "BLOCKED", PublicError(err)
			failures = append(failures, fmt.Errorf("%s %s: %w", binding.name, binding.Kind, err))
		}
		plans = append(plans, plan)
	}
	return plans, errors.Join(failures...)
}

func planNativeTarget(c config, b nativeBinding, approvals []nativeApproval, skip []string) (nativePlan, error) {
	approval := findNativeApproval(approvals, b)
	result := nativeResult(b, approval)
	if slices.Contains(skip, b.name) {
		result.Result, result.Reason = "SKIPPED", "explicitly skipped"
		return nativePlan{result: result}, nil
	}
	if approval.Path == "" {
		result.Result, result.Reason = "SKIPPED", "settings not approved"
		return nativePlan{result: result}, nil
	}
	plan := nativePlan{result: result, approval: approval, approvals: approvals}
	if err := validateNativePath(c, approval.Path); err != nil {
		return plan, err
	}
	desired, err := b.desired(approval)
	if err != nil {
		return plan, err
	}
	return plan.readAndMerge(c, b, desired)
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
