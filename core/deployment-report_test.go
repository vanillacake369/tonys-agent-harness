package core

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestDeploymentReportListsChangedIDsByDefault(t *testing.T) {
	changes := changeSet{Modified: 2, Details: []changeDetail{{"alpha", "modified"}, {"beta", "modified"}}}
	for _, tc := range []struct {
		name string
		d    deployment
	}{
		{name: "preview", d: deployment{plan: true, changed: true}},
		{name: "apply", d: deployment{changed: true}},
		{name: "verbose preview", d: deployment{plan: true, changed: true, verbose: true}},
	} {
		t.Run(tc.name+" text", func(t *testing.T) {
			// 수정된 기능 두 개를 가진 변경 집합을 텍스트로 보고한다.
			var output bytes.Buffer
			must(t, deploymentReportTo(tc.d, false, changes, &output))

			// 플래그와 무관하게 각 ID가 동작과 함께 한 줄씩 한 번만 표시된다.
			for _, want := range []string{"modified alpha\n", "modified beta\n"} {
				if strings.Count(output.String(), want) != 1 {
					t.Fatalf("expected one %q in %q", want, output.String())
				}
			}
		})
		t.Run(tc.name+" json", func(t *testing.T) {
			// 같은 변경 집합을 JSON으로 보고한다.
			tc.d.jsonOutput = true
			var output bytes.Buffer
			must(t, deploymentReportTo(tc.d, false, changes, &output))

			// 스키마 버전을 유지하면서 details에 두 ID를 채운다.
			var report struct {
				SchemaVersion int            `json:"schema_version"`
				Details       []changeDetail `json:"details"`
			}
			must(t, json.Unmarshal(output.Bytes(), &report))
			complete := report.SchemaVersion == 1 && len(report.Details) == 2 &&
				report.Details[0] == changeDetail{"alpha", "modified"} &&
				report.Details[1] == changeDetail{"beta", "modified"}
			if !complete {
				t.Fatalf("unexpected JSON details: %s", output.String())
			}
		})
	}
}

func TestDeploymentReportNamesEveryAction(t *testing.T) {
	// 추가, 수정, 삭제가 하나씩 있는 변경 집합을 플래그 없이 보고한다.
	changes := changeSet{Added: 1, Modified: 1, Removed: 1,
		Details: []changeDetail{{"alpha", "added"}, {"beta", "modified"}, {"gamma", "removed"}}}
	var output bytes.Buffer
	must(t, deploymentReportTo(deployment{plan: true, changed: true}, false, changes, &output))

	// 세 동작을 ID 순서대로 한 줄씩 표시한다.
	if !strings.Contains(output.String(), "added alpha\nmodified beta\nremoved gamma\n") {
		t.Fatalf("unexpected report: %q", output.String())
	}
}

func TestDeploymentReportKeepsCollisionDetailsBehindVerbose(t *testing.T) {
	// Provider 충돌 상세를 가진 배포 결과를 준비한다.
	check := providerCheck{Name: "kiro", Result: "CONFLICT", Conflicts: 1,
		Details: []providerCollision{{}}}
	d := deployment{plan: true, jsonOutput: true, providerChecks: []providerCheck{check}}

	// 기본 출력과 상세 출력을 각각 만든다.
	var brief, verbose bytes.Buffer
	must(t, deploymentReportTo(d, false, changeSet{}, &brief))
	d.verbose = true
	must(t, deploymentReportTo(d, false, changeSet{}, &verbose))

	// 충돌 경로 상세는 여전히 --verbose에서만 노출된다.
	type report struct {
		Checks []struct {
			Details []json.RawMessage `json:"details"`
		} `json:"provider_checks"`
	}
	var got, gotVerbose report
	must(t, json.Unmarshal(brief.Bytes(), &got))
	must(t, json.Unmarshal(verbose.Bytes(), &gotVerbose))
	if len(got.Checks) != 1 || len(got.Checks[0].Details) != 0 {
		t.Fatalf("default report exposed collision details: %s", brief.String())
	}
	if len(gotVerbose.Checks) != 1 || len(gotVerbose.Checks[0].Details) != 1 {
		t.Fatalf("verbose report dropped collision details: %s", verbose.String())
	}
}
