package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func (f sourceSelectionFixture) register(t *testing.T, s source) string {
	t.Helper()
	entry, err := json.Marshal(map[string]source{"fixture": s})
	must(t, err)
	path := filepath.Join(f.c.repo, legacySourceRegistryFile)
	put(t, path, string(entry))
	return path
}

func (f sourceSelectionFixture) use(t *testing.T) {
	t.Helper()
	home := filepath.Dir(filepath.Dir(filepath.Dir(f.c.data)))
	t.Setenv("HOME", home)
	vaultFixture{c: f.c}.use(t)
}

// 공개 진입점은 HOME에서 이력 위치를 정하므로 합성 홈과 설정을 맞춘다.
func newSourceHistoryFixture(t *testing.T) sourceSelectionFixture {
	t.Helper()
	f := newSourceSelectionFixture(t)
	f.c.data = filepath.Join(temp(t), ".local/share/tonys-agent-harness")
	f.use(t)
	return f
}

func (f sourceSelectionFixture) pins(t *testing.T) []sourceRecord {
	t.Helper()
	history, err := sourceHistoryRead(f.c)
	must(t, err)
	return history.records
}

func pinResults(records []sourceRecord) string {
	var results []string
	for _, r := range records {
		results = append(results, r.Result)
	}
	return strings.Join(results, " ")
}

func TestSourcePinKeepsPreviousSelectionWithoutKey(t *testing.T) {
	f := newSourceHistoryFixture(t)
	before := f.source(f.base, false)
	f.register(t, before)
	f.skill(t, "delta")
	next := f.commit(t, "next")
	must(t, os.RemoveAll(f.c.key))
	must(t, UpdateSource("fixture", next))
	must(t, UpdateSource("fixture", next))
	records := f.pins(t)
	if pinResults(records) != sourceCommitted || !reflect.DeepEqual(records[0].Before, before) ||
		records[0].After.Revision != next || records[0].After.ReviewedTree == "" {
		t.Fatalf("history = %+v", records)
	}
	report, err := ReadSourceHistory("fixture", false)
	must(t, err)
	if len(report.Pins) != 1 || report.Pins[0].Before.URL != "" || report.Pins[0].After.URL != "" {
		t.Fatalf("default history exposes the URL: %+v", report)
	}
	report, err = ReadSourceHistory("fixture", true)
	must(t, err)
	entry, err := json.Marshal(report.Pins[0].Before)
	must(t, err)
	var restored source
	must(t, json.Unmarshal(entry, &restored))
	if !reflect.DeepEqual(restored, before) {
		t.Fatalf("verbose entry cannot be registered again: %s", entry)
	}
	history, err := sourceHistoryRead(f.c)
	must(t, err)
	requirePrivateTree(t, history.dir)
	if inside(f.c.repo, history.dir) {
		t.Fatal("history is stored inside the checkout")
	}
}

func requirePrivateTree(t *testing.T, root string) {
	t.Helper()
	must(t, filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		must(t, err)
		want := os.FileMode(0600)
		if info.IsDir() {
			want = 0700
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s mode = %o", path, info.Mode().Perm())
		}
		return nil
	}))
}

func TestSourcePinHistoryFailureKeepsPin(t *testing.T) {
	f := newSourceHistoryFixture(t)
	path := f.register(t, f.source(f.base, false))
	f.skill(t, "delta")
	next := f.commit(t, "next")
	before, err := os.ReadFile(path)
	must(t, err)
	history, lock, err := sourceHistoryOpen(f.c)
	must(t, err)
	if err = UpdateSource("fixture", next); err == nil || !strings.Contains(err.Error(), "operation busy") {
		t.Fatalf("concurrent pin was not blocked: %v", err)
	}
	must(t, lock.Close())
	// 잠금을 잡은 뒤 기록 디렉터리가 사라진 상황으로 쓰기 실패를 만든다.
	history.dir = filepath.Join(history.dir, "missing")
	registry, err := sourceRegistryRead(f.c.repo)
	must(t, err)
	err = history.replace(sourceReplacement{name: "fixture", before: f.source(f.base, false),
		after: f.source(next, false), registry: registry, data: []byte("{}")})
	if err == nil || !strings.Contains(err.Error(), "source pin unchanged") {
		t.Fatalf("history failure = %v", err)
	}
	after, err := os.ReadFile(path)
	must(t, err)
	if string(after) != string(before) {
		t.Fatal("pin changed without history")
	}
}

func TestSourceInterruptedPinIsSettled(t *testing.T) {
	for name, want := range map[string]string{"replaced": sourceCommitted, "kept": sourceNotReplaced,
		"edited": sourceUnknown} {
		t.Run(name, func(t *testing.T) {
			f := newSourceHistoryFixture(t)
			path := f.register(t, f.source(f.base, false))
			old, err := os.ReadFile(path)
			must(t, err)
			f.skill(t, "delta")
			next := f.commit(t, "next")
			must(t, UpdateSource("fixture", next))
			history, err := sourceHistoryRead(f.c)
			must(t, err)
			must(t, history.close(sourcePending))
			switch name {
			case "kept":
				put(t, path, string(old))
			case "edited":
				f.register(t, f.source(f.base, true))
			}
			must(t, UpdateSource("fixture", f.base))
			if results := strings.Fields(pinResults(f.pins(t))); len(results) < 1 || results[0] != want {
				t.Fatalf("results = %v, want %s first", results, want)
			}
			pins, err := sourcesRead(f.c)
			must(t, err)
			if pins["fixture"].Revision != f.base {
				t.Fatal("settled history blocked the next pin")
			}
		})
	}
}

func TestSourceHistoryIsIndependentPerCheckout(t *testing.T) {
	f := newSourceHistoryFixture(t)
	f.register(t, f.source("", false))
	must(t, UpdateSource("fixture", f.base))
	other := f
	other.c.repo = filepath.Join(temp(t), "clone")
	other.c.state = filepath.Join(temp(t), "state")
	must(t, os.Mkdir(other.c.repo, 0700))
	put(t, filepath.Join(other.c.repo, "core/environment-public.txt"), "")
	other.register(t, f.source(f.base, false))
	other.use(t)
	report, err := ReadSourceHistory("fixture", false)
	must(t, err)
	if len(report.Pins) != 0 || exists(other.c.state) || len(f.pins(t)) != 1 {
		t.Fatalf("another checkout inherited history: %+v", report)
	}
	if _, err = ReadSourceHistory("missing", false); err == nil {
		t.Fatal("unknown source accepted")
	}
}

func TestSourceHistoryDamagedRecordExplainsExit(t *testing.T) {
	f := newSourceHistoryFixture(t)
	f.register(t, f.source("", false))
	must(t, UpdateSource("fixture", f.base))
	history, err := sourceHistoryRead(f.c)
	must(t, err)
	put(t, filepath.Join(history.dir, "p000001.json"), "{}")
	if err = UpdateSource("fixture", f.base); err == nil || !strings.Contains(err.Error(), "move "+history.dir) {
		t.Fatalf("damaged history = %v", err)
	}
}

// 등록 파일이 깨졌을 때 되돌릴 정보를 볼 수 있어야 한다.
func TestSourceHistoryReadsWithDamagedRegistry(t *testing.T) {
	f := newSourceHistoryFixture(t)
	path := f.register(t, f.source("", false))
	must(t, UpdateSource("fixture", f.base))
	put(t, path, "{broken")
	report, err := ReadSourceHistory("fixture", true)
	must(t, err)
	if len(report.Pins) != 1 || report.Pins[0].After.URL == "" {
		t.Fatalf("history = %+v", report)
	}
	if _, err = ReadSourceHistory("missing", false); err == nil {
		t.Fatal("damaged registry was ignored without history")
	}
}

func TestSourceRegistryWriteFailureClosesHistory(t *testing.T) {
	f := newSourceHistoryFixture(t)
	path := f.register(t, f.source(f.base, false))
	registry, err := sourceRegistryRead(f.c.repo)
	must(t, err)
	history, lock, err := sourceHistoryOpen(f.c)
	must(t, err)
	defer lock.Close()
	err = history.replace(sourceReplacement{name: "fixture", before: f.source(f.base, false),
		after: f.source(strings.Repeat("b", 40), false), registry: registry, data: []byte("{}"),
		check: func() error { return errors.New("registry changed") }})
	if err == nil || pinResults(f.pins(t)) != sourceNotReplaced {
		t.Fatalf("failed pin = %v, %s", err, pinResults(f.pins(t)))
	}
	assertSourceRegistryContents(t, path, string(registry.data))
}
