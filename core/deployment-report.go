package core

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

func deploymentReport(d deployment, drift bool, changes changeSet) error {
	return deploymentReportTo(d, drift, changes, os.Stdout)
}

/*
변경된 기능 ID와 동작은 플래그 없이 항상 보고한다.
apply는 Workspace 전체를 배포하므로 건수만으로는 다른 세션의 초안이 섞였는지 알 수 없다.
--verbose는 Provider 충돌 경로 상세만 추가하며, 보고는 Vault와 Runtime을 변경하지 않는다.
*/
func deploymentReportTo(d deployment, drift bool, changes changeSet, output io.Writer) error {
	var outcome = "UP_TO_DATE"
	switch {
	case d.settingsBlocked:
		outcome = "BLOCKED"
	case d.phases != nil || d.hasNativeResult("INCOMPLETE"):
		outcome = "INCOMPLETE"
	case d.plan:
		outcome = "PLANNED"
	case d.changed || drift || d.providersChanged || d.hasNativeResult("APPLIED"):
		outcome = "APPLIED"
	}
	var skippedConflicts int
	for _, row := range d.settings {
		if row.Result == nativeSkippedConflict {
			skippedConflicts++
		}
	}
	if !d.jsonOutput {
		fmt.Fprintf(output, "%s source_changed=%t runtime_changed=%t added=%d removed=%d modified=%d", outcome,
			d.changed, drift, changes.Added, changes.Removed, changes.Modified)
		if skippedConflicts != 0 {
			fmt.Fprintf(output, " skipped_conflict_count=%d", skippedConflicts)
		}
		fmt.Fprintln(output)
		fmt.Fprintf(output, "providers_changed=%t\n", d.providersChanged)
		if d.phases != nil {
			fmt.Fprintf(output, "vault=%s runtime=%s deployment_record=%s provider_links=%s failed_stage=%q\n",
				d.phases.Vault, d.phases.Runtime, d.phases.DeploymentRecord, d.phases.ProviderLinks, d.phases.Failed)
		}
		for _, item := range changes.Details {
			fmt.Fprintf(output, "%s %s\n", item.Action, item.ID)
		}
		writeReferenceReport(output, d.references)
		writeProviderReport(output, d)
		return nil
	}
	// 변경이 없어도 details는 빈 배열로 출력해 소비자가 null을 따로 처리하지 않게 한다.
	details := changes.Details
	if details == nil {
		details = []changeDetail{}
	}
	report := map[string]any{
		"schema_version": 1, "plan": d.plan, "source_changed": d.changed, "runtime_changed": drift,
		"added": changes.Added, "removed": changes.Removed, "modified": changes.Modified,
		"details": details, "providers_changed": d.providersChanged, "outcome": outcome,
	}
	if d.references != nil {
		report["reference_check"] = d.references
	}
	if len(d.providerChecks) != 0 {
		report["provider_checks"] = providerReportRows(d)
	}
	if len(d.settings) != 0 {
		report["provider_settings"] = d.settings
	}
	if skippedConflicts != 0 {
		report["skipped_conflict_count"] = skippedConflicts
	}
	if d.phases != nil {
		report["phase_results"] = d.phases
	}
	return json.NewEncoder(output).Encode(report)
}

func writeReferenceReport(output io.Writer, check *ReferenceCheck) {
	if check == nil {
		return
	}
	for _, r := range check.Broken {
		fmt.Fprintf(output, "WARNING: %s/%s references %s, which is not available after deployment\n",
			r.Skill, r.File, r.Target)
	}
	fmt.Fprintf(output, "reference_check skills=%d broken=%d (%s)\n", check.Skills, len(check.Broken), check.Scope)
}

func writeProviderReport(output io.Writer, d deployment) {
	for _, row := range providerReportRows(d) {
		fmt.Fprintf(output, "provider=%s approved=%t result=%s conflicts=%d\n",
			row.Name, row.Approved, row.Result, row.Conflicts)
		if row.Reason != "" || len(row.Details) > 0 {
			fmt.Fprintln(output, row.diagnostic())
		}
	}
	for _, row := range d.settings {
		fmt.Fprintf(output, "provider_settings=%s result=%s kind=%s path=%q written=%t keys=%s",
			row.Name, row.Result, row.Kind, row.Path, row.Written, strings.Join(row.Keys, ","))
		if len(row.ConflictKeys) != 0 {
			fmt.Fprintf(output, " conflict_keys=%q", strings.Join(row.ConflictKeys, ","))
		}
		if len(row.PreservedKeys) != 0 {
			fmt.Fprintf(output, " preserved_keys=%q", strings.Join(row.PreservedKeys, ","))
		}
		fmt.Fprintln(output)
		if row.Backup != "" {
			fmt.Fprintf(output, "Backup: %s\n", row.Backup)
		}
		if row.Reason != "" {
			fmt.Fprintln(output, row.Reason)
		}
	}
	if d.plan || d.settingsBlocked || d.phases != nil {
		return
	}
	for _, target := range d.providerTargets {
		fmt.Fprintf(output, "provider=%s result=CONNECTED\n", target.name)
	}
}

func (d deployment) hasNativeResult(result string) bool {
	for _, row := range d.settings {
		if row.Result == result {
			return true
		}
	}
	return false
}

func providerReportRows(d deployment) []providerCheck {
	if d.verbose {
		return d.providerChecks
	}
	checks := slices.Clone(d.providerChecks)
	for i := range checks {
		checks[i].Details = nil
	}
	return checks
}
