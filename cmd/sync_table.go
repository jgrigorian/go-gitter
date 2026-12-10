package cmd

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type syncPanelStyles struct {
	border lipgloss.Style
	header lipgloss.Style
	hint   lipgloss.Style
	accent lipgloss.Style
}

func (s syncPanelStyles) frame(table []string, width int) []string {
	b := lipgloss.RoundedBorder()
	lines := make([]string, 0, len(table)+2)
	lines = append(lines, s.border.Render(b.TopLeft+strings.Repeat(b.Top, width-2)+b.TopRight))
	for i, line := range table {
		body := " " + line + strings.Repeat(" ", max(0, width-3-ansi.StringWidth(line)))
		if i == 0 {
			body = s.header.Render(body)
		}
		lines = append(lines, s.border.Render(b.Left)+body+s.border.Render(b.Right))
	}
	return append(lines, s.border.Render(b.BottomLeft+strings.Repeat(b.Bottom, width-2)+b.BottomRight))
}

type syncTableRow struct {
	repository string
	branch     string
	status     string
}

func syncResultRow(result SyncResult, success, warning, failure lipgloss.Style) syncTableRow {
	row := syncTableRow{repository: syncSingleLine(result.Name), branch: syncSingleLine(result.Branch)}
	status := "failed"
	icon, style := "✗", failure
	switch {
	case result.Success:
		status = strings.Join(strings.Fields(result.diagnostic()), " ")
		icon, style = "✓", success
		if result.NonStandardBranch {
			icon, style = "⚠", warning
		}
	case result.Warning:
		status = "warning"
		icon, style = "⚠", warning
	}
	row.status = style.Render(icon + " " + status)
	return row
}

// renderSyncTable sizes columns against all rows so scrolling doesn't move them.
// A zero width keeps complete names in the final, scrollback-friendly report.
func renderSyncTable(rows []syncTableRow, start, end, width int, heading lipgloss.Style) []string {
	const gap = "  "
	nameWidth, branchWidth, statusWidth := len("Repository"), len("Branch"), len("Status")
	for _, row := range rows {
		nameWidth = max(nameWidth, ansi.StringWidth(row.repository))
		branchWidth = max(branchWidth, ansi.StringWidth(row.branch))
		statusWidth = max(statusWidth, ansi.StringWidth(row.status))
	}
	if width > 0 && nameWidth+branchWidth+statusWidth+2*len(gap) > width {
		// Leave room for the status and give narrower tables a usable name column.
		available := max(3, width-2*len(gap))
		nameWidth = min(nameWidth, max(1, available/2))
		branchWidth = min(branchWidth, max(1, available/4))
		statusWidth = min(statusWidth, available-nameWidth-branchWidth)
	}
	cell := func(text string, size int) string {
		text = ansi.Truncate(text, size, "…")
		return text + strings.Repeat(" ", max(0, size-ansi.StringWidth(text)))
	}
	line := func(name, branch, status string) string {
		return cell(name, nameWidth) + gap + cell(branch, branchWidth) + gap + ansi.Truncate(status, statusWidth, "…")
	}
	lines := []string{
		heading.Render(line("Repository", "Branch", "Status")),
		strings.Repeat("─", nameWidth) + gap + strings.Repeat("─", branchWidth) + gap + strings.Repeat("─", statusWidth),
	}
	for _, row := range rows[start:end] {
		branch := row.branch
		if branch == "" {
			branch = "—"
		}
		lines = append(lines, line(row.repository, branch, row.status))
	}
	return lines
}
