package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConnectUsesCodexSkillsDir(t *testing.T) {
	c := fixtureConfig(t)
	must(t, privateDir(c.runtime))
	generation := filepath.Join(c.runtime, "generation-test")
	must(t, os.Mkdir(generation, 0700))
	must(t, os.Mkdir(filepath.Join(generation, "example"), 0700))
	must(t, os.Symlink(generation, filepath.Join(c.runtime, "skills")))

	home := temp(t)
	t.Setenv("HOME", home)
	must(t, connect(c, []string{"codex"}))

	link := filepath.Join(home, ".codex", "skills")
	actual, err := os.Readlink(filepath.Join(link, "example"))
	must(t, err)
	if actual != filepath.Join(c.runtime, "skills", "example") {
		t.Fatalf("unexpected Codex Skills link: %s", actual)
	}
	if exists(filepath.Join(home, ".agents")) {
		t.Fatal("legacy Codex Skills directory created")
	}
}

func TestProviderCatalogOwnsNamesDefaultAndLinks(t *testing.T) {
	c := fixtureConfig(t)
	put(t, filepath.Join(c.repo, "provider/provider-catalog.json"), `{
  "providers": [
    {"name": "alpha", "skills_path": ".alpha/extensions", "default": true},
    {"name": "beta", "skills_path": ".config/beta/skills"}
  ]
}`)
	home := temp(t)
	t.Setenv("HOME", home)

	names, defaultName, err := providerNames(c)
	must(t, err)
	if strings.Join(names, ",") != "alpha,beta" || defaultName != "alpha" {
		t.Fatalf("unexpected provider catalog: %v default=%s", names, defaultName)
	}
	link, err := providerLink(c, "beta")
	must(t, err)
	if link != filepath.Join(home, ".config/beta/skills") {
		t.Fatalf("unexpected provider link: %s", link)
	}
}

func TestProviderCatalogRejectsUnsafePath(t *testing.T) {
	c := fixtureConfig(t)
	put(t, filepath.Join(c.repo, "provider/provider-catalog.json"), `{
  "providers": [
    {"name": "escape", "skills_path": "../outside", "default": true}
  ]
}`)
	if _, err := providerDefinitions(c); err == nil {
		t.Fatal("unsafe provider path accepted")
	}
}

func TestV17ProviderDisconnect(t *testing.T) {
	c := fixtureConfig(t)
	home := temp(t)
	t.Setenv("HOME", home)
	link := filepath.Join(home, ".codex", "skills")
	put(t, link, "unmanaged")
	if providerDisconnect(c, "codex") == nil {
		t.Fatal("unmanaged target removed")
	}
	must(t, os.Remove(link))
	must(t, os.Symlink(filepath.Join(c.runtime, "skills"), link))
	must(t, providerDisconnect(c, "codex"))
	if exists(link) {
		t.Fatal("managed link retained")
	}
	must(t, providerDisconnect(c, "codex"))
}

func TestProviderCoexistenceAndRepair(t *testing.T) {
	c := fixtureConfig(t)
	home := temp(t)
	t.Setenv("HOME", home)
	live := filepath.Join(c.runtime, "generation-test")
	must(t, os.MkdirAll(filepath.Join(live, "first"), 0700))
	must(t, os.Symlink(live, filepath.Join(c.runtime, "skills")))
	link, _ := providerLink(c, "codex")
	put(t, filepath.Join(link, "external", "SKILL.md"), "keep")
	state, err := providerState(c, "codex")
	must(t, err)
	if state != "DISABLED" {
		t.Fatal(state)
	}
	must(t, connect(c, []string{"codex"}))
	must(t, os.Remove(filepath.Join(link, "first")))
	state, err = providerState(c, "codex")
	must(t, err)
	if state != "DRIFTED" {
		t.Fatal(state)
	}
	plan, err := providerPreflight(c, live, providerPlanOptions{})
	must(t, err)
	must(t, providerReconcile(c, plan.targets))
	must(t, os.Mkdir(filepath.Join(live, "second"), 0700))
	put(t, filepath.Join(link, "second", "SKILL.md"), "external collision")
	if _, err = providerPreflight(c, live, providerPlanOptions{}); err == nil {
		t.Fatal("conflict accepted")
	}
	must(t, providerDisconnect(c, "codex"))
	if exists(filepath.Join(link, "first")) || !exists(filepath.Join(link, "external", "SKILL.md")) ||
		!exists(filepath.Join(link, "second", "SKILL.md")) {
		t.Fatal("incorrect ownership cleanup")
	}
}

func TestProviderConflictDoesNotApprove(t *testing.T) {
	c := fixtureConfig(t)
	t.Setenv("HOME", temp(t))
	live := filepath.Join(c.runtime, "generation-test")
	must(t, os.MkdirAll(filepath.Join(live, "first"), 0700))
	must(t, os.Symlink(live, filepath.Join(c.runtime, "skills")))
	link, _ := providerLink(c, "codex")
	put(t, filepath.Join(link, "first", "SKILL.md"), "external")
	if connect(c, []string{"codex"}) == nil {
		t.Fatal("conflict accepted")
	}
	if exists(providerMarker(c, "codex")) {
		t.Fatal("approval persisted despite conflict")
	}
}

func TestProviderPreservesOtherStateLinks(t *testing.T) {
	c := fixtureConfig(t)
	home := temp(t)
	t.Setenv("HOME", home)
	live := filepath.Join(c.runtime, "generation-test")
	must(t, os.MkdirAll(filepath.Join(live, "first"), 0700))
	must(t, os.Symlink(live, filepath.Join(c.runtime, "skills")))

	link, err := providerLink(c, "codex")
	must(t, err)
	put(t, filepath.Join(link, "external", "SKILL.md"), "keep")
	prior := filepath.Join(filepath.Dir(c.state), "0123456789abcdef", "runtime", "skills", "first")
	must(t, os.Symlink(prior, filepath.Join(link, "first")))

	state, err := providerState(c, "codex")
	must(t, err)
	if state != "MIGRATION_REQUIRED" {
		t.Fatalf("got %s want MIGRATION_REQUIRED", state)
	}
	if exists(providerMarker(c, "codex")) {
		t.Fatal("status implicitly approved provider migration")
	}

	if err := connect(c, []string{"codex"}); err == nil {
		t.Fatal("connect took ownership of another state link")
	}
	if exists(providerMarker(c, "codex")) {
		t.Fatal("conflicting connect recorded approval")
	}
	put(t, providerMarker(c, "codex"), "approved\n")
	if _, err := providerPreflight(c, live, providerPlanOptions{}); err == nil {
		t.Fatal("apply accepted another state link")
	}
	must(t, providerDisconnect(c, "codex"))
	target, err := os.Readlink(filepath.Join(link, "first"))
	must(t, err)
	if target != prior || !exists(filepath.Join(link, "external", "SKILL.md")) {
		t.Fatal("disconnect changed another state link or external skill")
	}
}

func TestProviderRejectsLookalikeManagedLink(t *testing.T) {
	c := fixtureConfig(t)
	home := temp(t)
	t.Setenv("HOME", home)
	live := filepath.Join(c.runtime, "generation-test")
	must(t, os.MkdirAll(filepath.Join(live, "first"), 0700))
	must(t, os.Symlink(live, filepath.Join(c.runtime, "skills")))

	link, err := providerLink(c, "codex")
	must(t, err)
	must(t, os.MkdirAll(link, 0700))
	external := filepath.Join(home, "outside", "0123456789abcdef", "runtime", "skills", "first")
	must(t, os.Symlink(external, filepath.Join(link, "first")))

	if err = connect(c, []string{"codex"}); err == nil {
		t.Fatal("lookalike unmanaged link migrated")
	}
	if exists(providerMarker(c, "codex")) {
		t.Fatal("rejected link persisted provider approval")
	}
	target, readErr := os.Readlink(filepath.Join(link, "first"))
	must(t, readErr)
	if target != external {
		t.Fatal("rejected unmanaged link changed")
	}
}

func TestProviderReconcileReportsPartialFailureAndRetry(t *testing.T) {
	c := fixtureConfig(t)
	t.Setenv("HOME", temp(t))
	live := filepath.Join(c.runtime, "generation-test")
	must(t, os.MkdirAll(filepath.Join(live, "fixture"), 0700))
	must(t, os.Symlink(live, filepath.Join(c.runtime, "skills")))

	for _, name := range []string{"claude", "codex", "kiro"} {
		put(t, providerMarker(c, name), "approved\n")
	}
	plan, err := providerPreflight(c, live, providerPlanOptions{})
	must(t, err)
	codex, err := providerLink(c, "codex")
	must(t, err)
	blocker := filepath.Join(codex, "fixture")
	put(t, blocker, "unmanaged")
	err = providerReconcile(c, plan.targets)
	for _, want := range []string{"completed=[claude]", "failed=codex", "pending=[kiro]"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("partial failure = %v, want %s", err, want)
		}
	}
	body, err := os.ReadFile(blocker)
	must(t, err)
	if string(body) != "unmanaged" {
		t.Fatal("partial reconciliation changed the external entry")
	}
	must(t, os.Rename(blocker, filepath.Join(c.state, "preserved")))
	must(t, providerReconcile(c, plan.targets))
	for _, target := range plan.targets {
		if !providerOwned(c, filepath.Join(target.link, "fixture")) {
			t.Fatalf("%s did not converge after retry", target.name)
		}
	}
}

func TestProviderPreviewUsesVerifiedSourceAttribution(t *testing.T) {
	c := fixtureConfig(t)
	t.Setenv("HOME", temp(t))
	candidate := filepath.Join(c.state, "candidate")
	const id = "skl-post-review-vpplab"
	must(t, os.MkdirAll(filepath.Join(candidate, id), 0700))
	link, err := providerLink(c, "claude")
	must(t, err)
	put(t, filepath.Join(link, id), "unmanaged")
	options := providerPlanOptions{
		preview: true,
		nodes: map[string]node{
			id: {Origin: "external", Provenance: &provenance{Source: "vpplab"}},
		},
	}
	plan, err := providerPreflight(c, candidate, options)
	must(t, err)
	if len(plan.checks) == 0 || len(plan.checks[0].Details) != 1 || len(plan.targets) != 0 {
		t.Fatalf("unexpected advisory preview: %+v", plan)
	}
	detail := plan.checks[0].Details[0]
	if detail.Origin != "source:vpplab" || detail.Path != ".claude/skills/"+id {
		t.Fatalf("unexpected source diagnostic: %+v", detail)
	}
}

func TestSetupApprovalReportsPartialWrite(t *testing.T) {
	c := fixtureConfig(t)
	providers := []SetupProvider{{Name: "claude"}, {Name: "codex"}, {Name: "kiro"}}
	must(t, os.Mkdir(providerMarker(c, "codex"), 0700))
	err := recordSetupApprovals(c, providers, []string{"claude", "codex", "kiro"})
	if err == nil || !strings.Contains(PublicError(err), "codex approval failed; recorded [claude]") {
		t.Fatalf("partial approval diagnostic = %v", err)
	}
	first, err := providerApproved(c, "claude")
	must(t, err)
	if !first || exists(providerMarker(c, "kiro")) {
		t.Fatal("setup lost a completed approval or continued after failure")
	}
}

func TestProviderConcurrentCreationDoesNotTakeOwnership(t *testing.T) {
	root := temp(t)
	link := filepath.Join(root, "provider", "skills")
	must(t, os.MkdirAll(link, 0700))
	first := config{state: filepath.Join(root, "aaaaaaaaaaaaaaaa")}
	second := config{state: filepath.Join(root, "bbbbbbbbbbbbbbbb")}
	first.runtime = filepath.Join(first.state, "runtime")
	second.runtime = filepath.Join(second.state, "runtime")

	start := make(chan struct{})
	results := make(chan error, 2)
	for _, state := range []config{first, second} {
		go func() {
			<-start
			_, err := providerAdd(state, link, "shared")
			results <- err
		}()
	}
	close(start)
	successes := 0
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			successes++
		case !os.IsExist(err):
			t.Fatalf("concurrent creation: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent successes = %d, want 1", successes)
	}

	path := filepath.Join(link, "shared")
	winner, err := os.Readlink(path)
	must(t, err)
	loser := first
	if providerOwned(first, path) {
		loser = second
	}
	if _, err = providerAdd(loser, link, "shared"); !os.IsExist(err) {
		t.Fatalf("retry took over the winning link: %v", err)
	}
	target, err := os.Readlink(path)
	must(t, err)
	if target != winner {
		t.Fatal("winner changed on retry")
	}
	_, err = providerAdd(loser, link, "disjoint")
	must(t, err)
	stale, err := providerStale(loser, link, nil)
	must(t, err)
	if len(stale) != 1 || stale[0] != filepath.Join(link, "disjoint") {
		t.Fatalf("unexpected links selected for cleanup: %v", stale)
	}
}
