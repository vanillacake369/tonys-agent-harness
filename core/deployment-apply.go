package core

import (
	"errors"
	"fmt"
)

/*
Vault와 Runtime은 별도의 단계다. Provider 대상까지 읽기 전용으로
검증한 다음 쓰기를 시작하며 앞 단계 실패 시 네이티브 쓰기를 보류한다.
*/
func deploy(c config, d deployment) error {
	candidate, linkErr := prepareDeployment(c, d)
	if candidate.target == "" {
		return linkErr
	}
	drift, changes, links := candidate.drift, candidate.changes, candidate.links
	d.providersChanged, d.references = links.changed, candidate.references
	d.providerChecks, d.providerTargets = links.checks, links.targets
	native, nativeErr := planNativeSettings(c, d.skipProviders, d.deferMCPConflicts, d.claudeProject)
	d.settings = nativeResults(native)
	if err := errors.Join(linkErr, nativeErr); err != nil {
		d.settingsBlocked = true
		d.phases = &deploymentProgress{Vault: "NOT_RUN", Runtime: "NOT_RUN", DeploymentRecord: "NOT_RUN",
			ProviderLinks: "NOT_RUN", Failed: "preflight"}
		deferPlannedSettings(&d, "preflight blocked")
		if !d.plan {
			d.changed, drift, d.providersChanged, changes = false, false, false, changeSet{}
		}
		return errors.Join(deploymentReport(d, drift, changes), fmt.Errorf("preflight blocked: %w", err))
	}
	if d.plan {
		return deploymentReport(d, drift, changes)
	}
	return applyDeployment(c, d, candidate, native)
}

type deploymentProgress struct {
	Vault   string `json:"vault"`
	Runtime string `json:"runtime"`
	// 활성화한 입력의 기록이다. 실패해도 Provider 단계는 계속한다.
	DeploymentRecord string                `json:"deployment_record"`
	ProviderLinks    string                `json:"provider_links"`
	Failed           string                `json:"failed_stage,omitempty"`
	Links            *providerLinkProgress `json:"link_targets,omitempty"`
}

/*
완료된 단계가 있는 실패는 그대로 보고한다.
Runtime 링크가 바뀌었거나 Provider 링크가 일부 쓰였으면 재시도 때 그 결과를 재사용한다.
*/
func applyDeployment(c config, d deployment, candidate deploymentCandidate, native []nativePlan) error {
	progress := deploymentProgress{Vault: "NOT_RUN", Runtime: "NOT_RUN", DeploymentRecord: "NOT_RUN",
		ProviderLinks: "NOT_RUN"}
	d.providersChanged = false
	if err := privateDir(c.runtime); err != nil {
		d.changed = false
		progress.Failed = "runtime preparation"
		return deploymentSettingsDeferred(d, false, changeSet{}, progress, err)
	}
	commit, err := commitDeployment(c, d)
	d.changed = commit.written
	if err != nil {
		progress.Vault, progress.Failed = "INCOMPLETE", "vault"
		return deploymentSettingsDeferred(d, false, changeSet{}, progress, err)
	}
	progress.Vault = "COMPLETED"
	drift, changes := candidate.drift, candidate.changes
	if err := activateDeployment(c, candidate); err != nil {
		live, readErr := livePath(c)
		changed := readErr == nil && live != candidate.live
		if !changed {
			changes = changeSet{}
		}
		progress.Runtime, progress.Failed = "INCOMPLETE", "runtime"
		failure := fmt.Errorf("vault phase completed; runtime activation or cleanup incomplete: %w", err)
		return deploymentSettingsDeferred(d, changed, changes, progress, errors.Join(failure, readErr))
	}
	progress.Runtime, progress.DeploymentRecord = "COMPLETED", "COMPLETED"
	recordErr := deploymentRecordSave(c, deploymentRecord{Version: c.version, Archive: commit.archive,
		Content: hashBytes(d.plain), Sources: d.sources})
	if recordErr != nil {
		progress.DeploymentRecord = "INCOMPLETE"
		recordErr = fmt.Errorf("runtime is active but its deployment record was not saved; "+
			"run harness apply to add it: %s", PublicError(recordErr))
	}
	links, err := providerReconcileObserved(c, candidate.links.targets)
	d.providersChanged = links.Changed
	if err != nil {
		progress.ProviderLinks, progress.Links, progress.Failed = "INCOMPLETE", &links, "provider links"
		failure := fmt.Errorf("runtime committed; %w", err)
		return deploymentSettingsDeferred(d, drift, changes, progress, errors.Join(recordErr, failure))
	}
	err = applyNativeSettings(c, native)
	d.settings = nativeResults(native)
	progress.ProviderLinks = "COMPLETED"
	switch {
	case err != nil:
		progress.Failed, d.phases = "provider settings", &progress
		err = fmt.Errorf("vault, runtime and provider link phases completed; provider settings incomplete: %w", err)
	case recordErr != nil:
		progress.Failed, d.phases = "deployment record", &progress
	}
	return errors.Join(deploymentReport(d, drift, changes), recordErr, err)
}

func activateDeployment(c config, candidate deploymentCandidate) error {
	if candidate.drift {
		return runtimeActivate(c, candidate.target)
	}
	return runtimeCleanup(c, candidate.live)
}

func deploymentSettingsDeferred(d deployment, drift bool, changes changeSet,
	progress deploymentProgress, cause error) error {
	d.phases = &progress
	deferPlannedSettings(&d, progress.Failed+" phase incomplete")
	return errors.Join(deploymentReport(d, drift, changes), cause)
}

func deferPlannedSettings(d *deployment, reason string) {
	for i, row := range d.settings {
		if row.Result == "PLANNED" {
			d.settings[i].Result = "DEFERRED"
			d.settings[i].Reason = reason
		}
	}
}

// apply는 열린 편집본도 명시적으로 저장하고 배포한다.
// Runtime 후보 검증 후에만 암호문을 교체한다.
func commitDeployment(c config, d deployment) (commit vaultCommit, resultErr error) {
	if d.editing {
		return lockCommit(c, d.stage, d.before, d.plain)
	}
	if !d.changed {
		return vaultCommit{archive: d.archiveBase}, nil
	}
	lock, err := vaultOperationLock(c)
	if err != nil {
		return commit, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	err = seal(c, d.plain, d.archiveBase)
	commit.written = vaultReplaced(err)
	if err != nil {
		return commit, err
	}
	commit.archive, err = currentArchiveFingerprint(c)
	return commit, err
}
