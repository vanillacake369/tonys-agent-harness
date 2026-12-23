package core

import "io"

// Application은 CLI 조립 경계에 노출되는 상태 없는 유스케이스 파사드다.
type Application struct {
	registry *nativeRegistry
	version  string
}

type nativeRegistry struct{ byName map[string]NativeAdapter }

func NewApplication(adapters ...NativeAdapter) Application {
	if len(adapters) == 0 {
		return Application{}
	}
	byName := make(map[string]NativeAdapter, len(adapters))
	for _, adapter := range adapters {
		byName[adapter.Name()] = adapter
	}
	return Application{registry: &nativeRegistry{byName: byName}}
}

// 버전은 배포 기록에만 쓰인다. 배포 여부를 판단하는 입력이 아니다.
func (a Application) WithVersion(version string) Application {
	a.version = version
	return a
}

func (a Application) nativeAdapters() map[string]NativeAdapter {
	if a.registry == nil {
		return nil
	}
	return a.registry.byName
}

func (Application) ReadStatus() (StatusReport, error) { return ReadStatus() }
func (a Application) Edit(target string) error        { return a.EditWorkspace(target, true) }
func (a Application) Reconcile(request ReconcileRequest) error {
	return a.runReconcile(request)
}
func (Application) Lock() error { return Lock() }

/*
Application은 workspace 상태를 직접 보유하지 않고 기존 잠금·검증 경계에 위임한다.
*/
func (Application) Unlock(mode string) error                            { return Unlock(mode) }
func (Application) Graph(request GraphRequest, output io.Writer) error  { return Graph(request, output) }
func (Application) Connect(name string) error                           { return Connect(name) }
func (Application) Disconnect(name string) error                        { return Disconnect(name) }
func (Application) ReadProviders(name string) ([]ProviderStatus, error) { return ReadProviders(name) }
func (Application) ReadProviderInventory(name string) (ProviderInventoryReport, error) {
	return ReadProviderInventory(name)
}
func (Application) ProviderNames() ([]string, error)                    { return ProviderNames() }
func (Application) UpdateSource(name, revision string) error            { return UpdateSource(name, revision) }
func (Application) ReadSources() ([]SourceStatus, error)                { return ReadSources() }
func (Application) ReadSourceDetails() (SourceDetailReport, error)      { return ReadSourceDetails() }
func (Application) CheckSources(name string) (SourceCheckReport, error) { return CheckSources(name) }
func (Application) DiffSource(name, revision string) (SourceDiffReport, error) {
	return DiffSource(name, revision)
}
func (Application) ReadSourceHistory(name string, verbose bool) (SourceHistoryReport, error) {
	return ReadSourceHistory(name, verbose)
}
func (Application) PruneSourceCache(plan bool) (SourceCachePruneResult, error) {
	return PruneSourceCache(plan)
}

func (Application) ReadVaultHistory() (VaultHistoryReport, error) { return ReadVaultHistory() }
func (Application) RestoreVault(id string, plan bool) (VaultRestoreReport, error) {
	return RestoreVault(id, plan)
}
func (Application) RelocateVaultHistory(oldPath string) error { return RelocateVaultHistory(oldPath) }

func (Application) SetupRepository() error { return SetupRepository() }

func (a Application) EditWorkspace(target string, apply bool) error {
	return a.editWorkspace(target, apply)
}
