package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type providerTarget struct {
	name, link, relative string
}

type providerCollision struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Origin string `json:"origin"`
	Kind   string `json:"kind"`
	Action string `json:"action"`
}

type providerCheck struct {
	Name      string              `json:"name"`
	Approved  bool                `json:"approved"`
	Result    string              `json:"result"`
	Conflicts int                 `json:"conflict_count"`
	Details   []providerCollision `json:"details,omitempty"`
	Reason    string              `json:"reason,omitempty"`
	state     providerStateValue
}

type providerPlanOptions struct {
	preview bool
	skip    []string
	nodes   map[string]node
}

type providerPlan struct {
	targets []providerTarget
	checks  []providerCheck
	changed bool
}

func (row providerCheck) diagnostic() string {
	var message strings.Builder
	fmt.Fprintf(&message, "provider %s %s", row.Name, strings.ToLower(row.Result))
	if row.Reason != "" {
		fmt.Fprintf(&message, ": %s", row.Reason)
	}
	for _, detail := range row.Details {
		fmt.Fprintf(&message, "\n  %s origin=%s path=%s: %s; %s",
			detail.ID, detail.Origin, detail.Path, detail.Kind, detail.Action)
	}
	return message.String()
}

func providerPathReady(c config, link string) error {
	parent := filepath.Dir(link)
	if !exists(parent) {
		parent = filepath.Dir(parent)
	}
	if err := providerSafeDir(parent); err != nil {
		return err
	}
	if !exists(link) || providerLegacy(c, link) {
		return nil
	}
	return providerSafeDir(link)
}

/*
미리보기 검사와 실제 적용은 같은 최종 ID와 소유권 판정을 사용한다.
외부 경로의 대상이 끊어져도 해당 디렉터리 항목은 사용자의 소유로 남는다.
*/
func checkProvider(c config, target providerTarget, ids []string, nodes map[string]node) providerCheck {
	row := providerCheck{Name: target.name, Result: "READY"}
	if err := providerPathReady(c, target.link); err != nil {
		row.Result, row.Reason = "UNAVAILABLE", PublicError(err)
		return row
	}
	state, idsInConflict, err := inspectProviderIDs(c, target.link, ids)
	if err != nil {
		row.Result, row.Reason = "UNAVAILABLE", PublicError(err)
		return row
	}
	row.state = state
	if state == providerConflict {
		row.Result = "CONFLICT"
	}
	for _, id := range idsInConflict {
		row.Details = append(row.Details, describeProviderCollision(c, target, id, nodes[id]))
	}
	row.Conflicts = len(row.Details)
	return row
}

func describeProviderCollision(c config, target providerTarget, id string, n node) providerCollision {
	detail := providerCollision{
		ID: id, Path: filepath.ToSlash(filepath.Join(target.relative, id)), Origin: "unknown",
		Kind: "unmanaged entry", Action: "preserve the entry and resolve the conflict with its owner",
	}
	switch {
	case n.Origin == "external" && n.Provenance != nil && idValid(n.Provenance.Source):
		detail.Origin = "source:" + n.Provenance.Source
	case n.Origin == "private":
		detail.Origin = "vault"
	}
	path := filepath.Join(target.link, id)
	if providerOwnershipRead(c, path) == providerPrior {
		detail.Kind = "another Harness state"
		detail.Action = "run harness provider disconnect " + target.name + " in the previous state"
		return detail
	}
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		detail.Kind = "external link"
		_, err = os.Stat(path)
		if os.IsNotExist(err) {
			detail.Kind = "dangling external link"
			detail.Action = "move the link outside skills to preserve it, then retry"
		}
	}
	return detail
}

func providerSkipCheck(c config, target providerTarget, approved bool) providerCheck {
	row := providerCheck{Name: target.name, Approved: approved, Result: "SKIPPED",
		Reason: "deferred for this invocation; approval unchanged"}
	if providerLegacy(c, target.link) {
		return providerSkipWithManagedLinks(row)
	}
	if err := providerPathReady(c, target.link); err != nil {
		row.Result, row.Reason = "UNAVAILABLE", PublicError(err)
		return row
	}
	current, err := providerStale(c, target.link, nil)
	if err != nil && !os.IsNotExist(err) {
		row.Result, row.Reason = "UNAVAILABLE", PublicError(err)
		return row
	}
	if len(current) != 0 {
		return providerSkipWithManagedLinks(row)
	}
	if !approved {
		row.Reason = "already excluded because the provider is not approved"
	}
	return row
}

func providerSkipWithManagedLinks(row providerCheck) providerCheck {
	row.Result = "CONFLICT"
	row.Reason = "managed links still follow the shared runtime; run harness provider disconnect " + row.Name
	return row
}

/*
사전 검사는 모든 필수 Provider의 충돌을 모은 다음 저장 여부를 결정한다.
미리보기만 미승인 Provider를 읽으며 이때 발견한 충돌은 연결 안내로 남긴다.
*/
func providerPreflight(c config, root string, options providerPlanOptions) (providerPlan, error) {
	definitions, err := providerDefinitions(c)
	if err != nil {
		return providerPlan{}, err
	}
	for _, name := range options.skip {
		if !slices.ContainsFunc(definitions, func(d providerDefinition) bool { return name == d.Name }) {
			return providerPlan{}, fmt.Errorf("unknown provider to skip: %q", name)
		}
	}
	ids, err := providerIDs(root)
	if err != nil {
		return providerPlan{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return providerPlan{}, err
	}
	slices.SortFunc(definitions, func(a, b providerDefinition) int { return strings.Compare(a.Name, b.Name) })
	var plan providerPlan
	var problems []error
	for _, d := range definitions {
		target := providerTarget{d.Name, filepath.Join(home, d.SkillsPath), d.SkillsPath}
		if err := plan.check(c, target, ids, options); err != nil {
			problems = append(problems, err)
		}
	}
	return plan, errors.Join(problems...)
}

func (plan *providerPlan) check(c config, target providerTarget, ids []string, opts providerPlanOptions) error {
	approved, err := providerApproved(c, target.name)
	if err != nil {
		return fmt.Errorf("provider %s: %s", target.name, PublicError(err))
	}
	approved = approved || providerLegacy(c, target.link)
	if slices.Contains(opts.skip, target.name) {
		row := providerSkipCheck(c, target, approved)
		plan.checks = append(plan.checks, row)
		if row.Result != "SKIPPED" {
			return errors.New(row.diagnostic())
		}
		return nil
	}
	if !approved && !opts.preview {
		return nil
	}
	row := checkProvider(c, target, ids, opts.nodes)
	row.Approved = approved
	blocked := approved && row.Result != "READY"
	if opts.preview || blocked {
		plan.checks = append(plan.checks, row)
	}
	if blocked {
		return errors.New(row.diagnostic())
	}
	if approved {
		plan.targets = append(plan.targets, target)
		plan.changed = plan.changed || row.state != providerConnected
	}
	return nil
}
