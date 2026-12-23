package core

import (
	"errors"
	"fmt"
	"os"
	"reflect"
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
	Native      []SetupNativeTarget
	native      setupNativeState
	state       string
	archive     string
	key         string
	status      setupStatus
}

type setupStatus struct {
	archive, workspace, runtime, key, legacy bool
}

type SetupRequest struct {
	Details       SetupDetails
	Source        string
	Approve       []string
	Native        []SetupNativeChoice
	ClaudeLegacy  string
	ClaudeProject string
}

func (a Application) SetupDetails(project string) (SetupDetails, error) {
	c, err := loadConfig()
	if err != nil {
		return SetupDetails{}, err
	}
	c.native = a.nativeAdapters()
	return readSetupDetails(c, project)
}

func readSetupDetails(c config, project string) (SetupDetails, error) {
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
	details.native, err = describeNativeSetup(c, project)
	if err != nil {
		return SetupDetails{}, err
	}
	details.Native = details.native.targets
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
func (a Application) ConfigureSetup(req SetupRequest) error {
	if req.Source == "" && len(req.Approve) == 0 && len(req.Native) == 0 && req.ClaudeLegacy == "" {
		return SetupRepository()
	}
	return withState(false, func(c config) error {
		c.native, c.version = a.nativeAdapters(), a.version
		details, err := readSetupDetails(c, req.ClaudeProject)
		if err != nil {
			return err
		}
		if !details.matches(req.Details) {
			return errors.New("setup state changed while waiting for input; run harness setup again")
		}
		if err = validateSetupApproval(details, req); err != nil {
			return err
		}
		next, err := nextNativeApprovals(c, req, details.native)
		if err != nil {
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
		if err = recordSetupApprovals(c, details.Providers, req.Approve); err != nil {
			return err
		}
		if slices.Equal(next, details.native.rows) {
			return nil
		}
		return writeNativeApprovals(c, next)
	})
}

func (d SetupDetails) matches(previous SetupDetails) bool {
	return d.Repository == previous.Repository && d.state == previous.state &&
		d.archive == previous.archive && d.key == previous.key &&
		d.status == previous.status && slices.Equal(d.Providers, previous.Providers) &&
		slices.Equal(d.native.rows, previous.native.rows) && reflect.DeepEqual(d.Native, previous.Native)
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
		definition, err := providerDefinitionRead(c, provider.Name)
		if err == nil {
			err = providerApprove(c, definition)
		}
		if err != nil {
			return fmt.Errorf("provider %s approval failed; recorded %v; retry harness setup: %s",
				provider.Name, recorded, PublicError(err))
		}
		recorded = append(recorded, provider.Name)
	}
	return nil
}

func SetupTerminal() bool { return terminalInput() && terminalFile(os.Stderr) }
