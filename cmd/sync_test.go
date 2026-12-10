package cmd

import (
	"bytes"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestSyncDashboardUpdatesAndScrolls(t *testing.T) {
	rows := []SyncResult{{Name: "alpha"}, {Name: "beta"}, {Name: "gamma"}}
	positions := map[int]int{2: 0, 5: 1, 8: 2}
	var style lipgloss.Style
	model := newSyncDashboard(rows, positions, nil, "pulling", style, style, style, style)
	model.Update(tea.WindowSizeMsg{Width: 80, Height: 8})
	view := model.View()
	compact := strings.Join(strings.Fields(view), " ")
	if !strings.Contains(compact, "Pull updates · 0/3 complete") || !strings.Contains(view, "╭") || !strings.Contains(view, "╰") || !strings.Contains(compact, "Repository Branch Status") || !strings.Contains(compact, "alpha — · pulling") || !strings.Contains(compact, "beta — · pulling") || strings.Contains(view, "gamma") {
		t.Fatalf("unexpected first page:\n%s", view)
	}

	// A result for an off-screen repository must update its own row.
	model.Update(SyncResult{OriginalIndex: 8, Name: "gamma", Success: true, NonStandardBranch: true, Message: "pulled changes"})
	model.Update(SyncResult{OriginalIndex: 5, Name: "beta", Warning: true, Message: "pull failed\nno upstream"})
	model.Update(tea.KeyMsg{Type: tea.KeyEnd})
	view = model.View()
	compact = strings.Join(strings.Fields(view), " ")
	if !strings.Contains(compact, "2/3 complete") || !strings.Contains(compact, "gamma — ⚠ pulled") || !strings.Contains(compact, "beta — ⚠ warning") || strings.Contains(view, "no upstream") || strings.Contains(view, "alpha") {
		t.Fatalf("unexpected last page:\n%s", view)
	}

	model.Update(tea.WindowSizeMsg{Width: 42, Height: 9})
	view = model.View()
	if !strings.Contains(view, "alpha") || !strings.Contains(view, "gamma") {
		t.Fatalf("expected both rows after resizing:\n%s", view)
	}
	lines := strings.Split(view, "\n")
	if len(lines) != 9 {
		t.Fatalf("expected the panel to fill 9 rows, got %d", len(lines))
	}
	for i, line := range lines[1 : len(lines)-1] {
		if ansi.StringWidth(line) != 41 {
			t.Fatalf("frame row %d does not fit 41 cells: %q", i, line)
		}
	}
}

func TestSyncDashboardStaysOpenAfterCompletion(t *testing.T) {
	rows := []SyncResult{{Name: "alpha"}, {Name: "beta"}}
	var style lipgloss.Style
	model := newSyncDashboard(rows, nil, nil, "fetching", style, style, style, style)
	model.Update(tea.WindowSizeMsg{Width: 80, Height: 7})
	quit := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}}
	if _, cmd := model.Update(quit); cmd != nil {
		t.Fatal("quit should not close a running dashboard")
	}
	if _, cmd := model.Update(syncDashboardDone{}); cmd != nil {
		t.Fatal("completion should not close the dashboard")
	}
	if view := model.View(); !strings.Contains(view, "q/Enter Close") {
		t.Fatalf("completed dashboard is missing the close hint:\n%s", view)
	}
	model.Update(tea.KeyMsg{Type: tea.KeyDown})
	if view := model.View(); !strings.Contains(view, "beta") || strings.Contains(view, "alpha") {
		t.Fatalf("completed dashboard should still scroll:\n%s", view)
	}
	for _, key := range []tea.KeyMsg{quit, {Type: tea.KeyEnter}, {Type: tea.KeyCtrlC}} {
		_, cmd := model.Update(key)
		if cmd == nil {
			t.Fatalf("%s did not quit the completed dashboard", key.String())
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatalf("%s did not return a quit message", key.String())
		}
	}
}

func TestRenderSyncTableFitsNarrowTerminal(t *testing.T) {
	rows := []syncTableRow{{repository: "長いリポジトリ名", branch: "feature/long-branch", status: "✓ fetched (1 update available)"}}
	for _, line := range renderSyncTable(rows, 0, 1, 24, lipgloss.Style{}) {
		if ansi.StringWidth(line) > 24 {
			t.Fatalf("line exceeds available columns: %q", line)
		}
	}
	full := strings.Join(renderSyncTable(rows, 0, 1, 0, lipgloss.Style{}), "\n")
	if !strings.Contains(full, rows[0].repository) || !strings.Contains(full, rows[0].branch) || !strings.Contains(full, rows[0].status) {
		t.Fatalf("unbounded report truncated a cell:\n%s", full)
	}
}

func TestPrintSyncErrors(t *testing.T) {
	var out bytes.Buffer
	var style lipgloss.Style
	ok := SyncResult{Name: "success", Success: true, NonStandardBranch: true}
	printSyncErrors(&out, []SyncResult{ok}, style)
	if out.Len() != 0 {
		t.Fatalf("successful results should not print an error report: %q", out.String())
	}

	printSyncErrors(&out, []SyncResult{
		ok,
		{Name: "pull", Branch: "main", Warning: true, Message: "pull failed: no upstream\nset an upstream to continue"},
		{Name: "fetch", Message: "fetch failed: remote unavailable"},
	}, style)
	want := "\nThe following errors occurred:\n" +
		"  • pull (main): pull failed: no upstream\n    set an upstream to continue\n" +
		"  • fetch: fetch failed: remote unavailable\n"
	if got := out.String(); got != want {
		t.Fatalf("unexpected error report:\n%s", got)
	}
}
