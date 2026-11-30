package core

import (
	"errors"
	"fmt"
	"os"
	"slices"
)

type SetupProvider struct {
	Name       string
	Approved   bool
	skillsPath string
}

type SetupDetails struct {
	Repository  string
	NeedsSource bool
	Providers   []SetupProvider
	state       string
	archive     string
	key         string
	status      setupStatus
}

type setupStatus struct {
	archive, workspace, runtime, key, legacy bool
}

type SetupRequest struct {
	Details SetupDetails
	Source  string
	Approve []string
}

func (Application) SetupDetails() (SetupDetails, error) {
	c, err := loadConfig()
	if err != nil {
		return SetupDetails{}, err
	}
	return readSetupDetails(c)
}

func readSetupDetails(c config) (SetupDetails, error) {
	report, err := readStatus(c)
	if err != nil {
		return SetupDetails{}, err
	}
	providers, err := providerDefinitions(c)
	if err != nil {
		return SetupDetails{}, err
	}
	details := SetupDetails{
		Repository: c.repo, state: c.state, archive: c.archive, key: c.key,
		status: setupStatus{report.ArchiveExists, report.WorkspaceExists, exists(c.runtime),
			report.KeyExists, report.LegacyPlaintext},
	}
	details.NeedsSource = !details.status.archive && !details.status.workspace &&
		!details.status.runtime && !details.status.legacy
	for _, provider := range providers {
		approved, err := providerApproved(c, provider.Name)
		if err != nil {
			return SetupDetails{}, err
		}
		link, err := providerLink(c, provider.Name)
		if err != nil {
			return SetupDetails{}, err
		}
		details.Providers = append(details.Providers, SetupProvider{
			Name: provider.Name, Approved: approved || providerLegacy(c, link), skillsPath: provider.SkillsPath,
		})
	}
	return details, nil
}

/*
승인은 확인한 체크아웃과 Provider 목록에만 적용한다.
사용자 입력을 기다리는 동안 잠금을 잡지 않으므로 기록 직전에 다시 검증한다.
*/
func (Application) ConfigureSetup(req SetupRequest) error {
	if req.Source == "" && len(req.Approve) == 0 {
		return SetupRepository()
	}
	return withState(false, func(c config) error {
		details, err := readSetupDetails(c)
		if err != nil {
			return err
		}
		if !details.matches(req.Details) {
			return errors.New("setup state changed while waiting for input; run harness setup again")
		}
		if err = validateSetupApproval(details, req); err != nil {
			return err
		}
		if req.Source != "" {
			if err = setupPrepare(c, []string{req.Source}); err != nil {
				return err
			}
		}
		if len(req.Approve) > 0 {
			if err = keyValidate(c); err != nil {
				return err
			}
		}
		if err = registerRepository(c); err != nil {
			return fmt.Errorf("checkout registration failed; retry harness setup: %s", PublicError(err))
		}
		return recordSetupApprovals(c, details.Providers, req.Approve)
	})
}

func (d SetupDetails) matches(previous SetupDetails) bool {
	return d.Repository == previous.Repository && d.state == previous.state &&
		d.archive == previous.archive && d.key == previous.key &&
		d.status == previous.status && slices.Equal(d.Providers, previous.Providers)
}

func validateSetupApproval(d SetupDetails, req SetupRequest) error {
	for _, name := range req.Approve {
		if !slices.ContainsFunc(d.Providers, func(p SetupProvider) bool { return p.Name == name }) {
			return fmt.Errorf("unknown provider %q", name)
		}
	}
	if len(req.Approve) > 0 && req.Source == "" && (!d.status.key || !d.status.archive && !d.status.workspace) {
		return errors.New("prepare or restore the workspace and key before approving providers")
	}
	return nil
}

func recordSetupApprovals(c config, providers []SetupProvider, names []string) error {
	var recorded []string
	for _, provider := range providers {
		if provider.Approved || !slices.Contains(names, provider.Name) {
			continue
		}
		if err := atomicWrite(providerMarker(c, provider.Name), []byte("approved\n")); err != nil {
			return fmt.Errorf("provider %s approval failed; recorded %v; retry harness setup: %s",
				provider.Name, recorded, PublicError(err))
		}
		recorded = append(recorded, provider.Name)
	}
	return nil
}

func SetupTerminal() bool { return terminalInput() && terminalFile(os.Stderr) }
