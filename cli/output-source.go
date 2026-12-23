package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"tonys-agent-harness/core"
)

// 여러 줄을 모아 한 번에 쓰므로 쓰기 오류를 한 곳에서 처리한다.
func writeLines(out io.Writer, lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	_, err := fmt.Fprintln(out, strings.Join(lines, "\n"))
	return err
}

func renderSourceDetails(out io.Writer, report core.SourceDetailReport) error {
	var lines []string
	for _, r := range report.Sources {
		lines = append(lines, fmt.Sprintf("%s pinned=%t revision=%s active=%s deployment_pending=%s",
			r.Name, r.Pinned, r.Revision, r.Active, r.Pending))
	}
	for _, warning := range report.Warnings {
		lines = append(lines, "WARNING: "+warning)
	}
	return writeLines(out, lines)
}

func renderSourceChecks(out io.Writer, report core.SourceCheckReport) error {
	var lines []string
	for _, r := range report.Sources {
		lines = append(lines, fmt.Sprintf("%s state=%s revision=%s remote=%s checked_at=%s",
			r.Name, r.State, r.Revision, r.Remote, r.CheckedAt))
		if r.Error != "" {
			lines = append(lines, "WARNING: "+r.Error)
		}
	}
	return writeLines(out, lines)
}

func renderSourceDiff(out io.Writer, r core.SourceDiffReport) error {
	lines := []string{fmt.Sprintf("%s from=%s to=%s content_changed=%t", r.Name, r.From, r.To, r.ContentChanged)}
	for _, skill := range r.Skills {
		lines = append(lines, fmt.Sprintf("%s %s (%s)", skill.Action, skill.ID, skill.RuntimeID))
		for _, file := range skill.Files {
			lines = append(lines, "  "+file)
		}
	}
	for _, path := range r.Missing {
		lines = append(lines, "WARNING: selected path is missing in the candidate; pin would fail: "+path)
	}
	for _, id := range r.Collisions {
		lines = append(lines, "WARNING: ID is already used by another active capability: "+id)
	}
	if !r.CollisionsChecked {
		lines = append(lines, "WARNING: ID collisions were not checked; the active runtime cannot be read")
	}
	return writeLines(out, lines)
}

func renderSourceHistory(out io.Writer, r core.SourceHistoryReport, verbose bool) error {
	if len(r.Pins)+len(r.Deployments)+len(r.Warnings) == 0 {
		return writeLines(out, []string{"No history yet; it starts with the next pin or apply"})
	}
	var lines []string
	for _, pin := range r.Pins {
		lines = append(lines, fmt.Sprintf("pin %s time=%s result=%s", pin.ID, pin.Time, pin.Result),
			"  before "+selectionText(pin.Before, verbose), "  after  "+selectionText(pin.After, verbose))
	}
	for _, d := range r.Deployments {
		lines = append(lines, fmt.Sprintf("deployment %s time=%s generation=%s active=%t",
			d.ID, d.Time, d.Generation, d.Active), "  used   "+selectionText(d.Selection, verbose))
	}
	for _, warning := range r.Warnings {
		lines = append(lines, "WARNING: "+warning)
	}
	return writeLines(out, lines)
}

// verbose는 등록 파일의 해당 항목에 그대로 넣을 수 있는 JSON을 출력한다.
func selectionText(s core.SourceSelection, verbose bool) string {
	if verbose {
		data, err := json.Marshal(s)
		if err != nil {
			return err.Error()
		}
		return string(data)
	}
	phases, err := json.Marshal(s.Phases)
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("revision=%s path=%s id=%s collection=%t select_by_phase=%t phases=%s",
		s.Revision, s.Path, s.ID, s.Collection, s.SelectByPhase, phases)
}
