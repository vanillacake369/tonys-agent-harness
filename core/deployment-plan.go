package core

import "path/filepath"

type deployment struct {
	stage, root, archiveBase                    string
	nodes                                       map[string]node
	sources                                     map[string]source
	references                                  *ReferenceCheck
	plain, before                               []byte
	changed, plan, editing, jsonOutput, verbose bool
	providersChanged, settingsBlocked           bool
	deferMCPConflicts                           bool
	claudeProject                               string
	phases                                      *deploymentProgress
	skipProviders                               []string
	providerChecks                              []providerCheck
	providerTargets                             []providerTarget
	settings                                    []providerSettingsResult
}

type deploymentCandidate struct {
	references *ReferenceCheck
	target     string
	live       string
	drift      bool
	changes    changeSet
	links      providerPlan
}

/*
활성 Runtime과 최종 후보의 차이를 계산한다.
Vault나 기존 Provider 파일에 쓰기 전에 각 Provider의 변경안과 충돌을 확인한다.
*/
func prepareDeployment(c config, d deployment) (deploymentCandidate, error) {
	var candidate deploymentCandidate
	if err := existingPrivateDir(c.runtime); err != nil {
		return candidate, err
	}
	live, err := livePath(c)
	if err != nil {
		return candidate, err
	}
	staleActivation, err := activationLink(c)
	if err != nil {
		return candidate, err
	}
	target := filepath.Join(d.stage, "bundle")
	if err = runtimeBuild(c, d.root, target, d.nodes); err != nil {
		return candidate, err
	}
	references, err := referenceScan(target, d.nodes)
	if err != nil {
		return candidate, err
	}
	desired, err := digest(target)
	if err != nil {
		return candidate, err
	}
	actual := ""
	if live != "" {
		actual, err = digest(live)
		if err != nil {
			return candidate, err
		}
	}
	changes, err := runtimeDiff(live, target)
	if err != nil {
		return candidate, err
	}
	candidate = deploymentCandidate{target: target, live: live,
		drift: desired != actual || staleActivation != "", changes: changes, references: references}
	options := providerPlanOptions{preview: d.plan, skip: d.skipProviders, nodes: d.nodes}
	candidate.links, err = providerPreflight(c, target, options)
	return candidate, err
}
