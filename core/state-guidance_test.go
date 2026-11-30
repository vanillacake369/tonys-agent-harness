package core

import "testing"

func TestLifecycleGuidance(t *testing.T) {
	for _, tc := range []struct {
		name             string
		state            StatusReport
		runtimeDirectory bool
		want             string
	}{
		{"new", StatusReport{}, false, "harness setup"},
		{"lost vault", StatusReport{RuntimeExists: true}, true, "restore the existing encrypted Vault"},
		{"missing key", StatusReport{ArchiveExists: true}, false, "restore the age key for this Vault"},
		{"restore", StatusReport{ArchiveExists: true, KeyExists: true}, false, "harness apply"},
		{"editing", StatusReport{ArchiveExists: true, KeyExists: true, WorkspaceExists: true, RuntimeExists: true},
			true, "harness apply --dry-run"},
		{"another state owns the provider", StatusReport{ArchiveExists: true, KeyExists: true, RuntimeExists: true,
			Providers: []ProviderStatus{{Name: "kiro", State: "MIGRATION_REQUIRED"}}}, true,
			"disconnect kiro from the previous Harness state before connecting"},
		{"approved provider conflict", StatusReport{ArchiveExists: true, KeyExists: true, RuntimeExists: true,
			Providers: []ProviderStatus{{Name: "kiro", State: "CONFLICT"}}}, true, "harness apply --dry-run --verbose"},
		{"connected", StatusReport{ArchiveExists: true, KeyExists: true, RuntimeExists: true,
			Providers: []ProviderStatus{{Name: "codex", State: "CONNECTED"}}}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := statusNext(tc.state, tc.runtimeDirectory, "codex"); got != tc.want {
				t.Fatalf("guidance = %q, want %q", got, tc.want)
			}
		})
	}
}
