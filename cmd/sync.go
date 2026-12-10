package cmd

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/jgrigorian/go-gitter/internal/config"
	"github.com/spf13/cobra"
)

// SyncResult holds the result of syncing a single repository
type SyncResult struct {
	Name              string
	Success           bool
	Warning           bool
	Message           string
	Branch            string
	NonStandardBranch bool
	OriginalIndex     int // Index in original config.Repositories slice
}

var syncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Fetch updates for tracked repositories (use --pull to apply them)",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.Load()
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}

		out := cmd.OutOrStdout()
		if len(cfg.Repositories) == 0 {
			fmt.Fprintln(out, "No repositories to sync.")
			return nil
		}

		// Get flags
		group, _ := cmd.Flags().GetString("group")
		pull, _ := cmd.Flags().GetBool("pull")
		activity, completed := "fetching", "fetched"
		if pull {
			activity, completed = "pulling", "pulled"
		}

		// Build a slice of repos to sync with their original indices
		type repoWithIndex struct {
			repo    config.Repository
			origIdx int
		}
		reposToSync := make([]repoWithIndex, 0, len(cfg.Repositories))

		for i, r := range cfg.Repositories {
			if group == "" || r.Group == group {
				reposToSync = append(reposToSync, repoWithIndex{repo: r, origIdx: i})
			}
		}

		now := time.Now()

		total := len(reposToSync)
		resultChan := make(chan SyncResult, total)
		var mu sync.Mutex // Protects config updates.

		rows := make([]SyncResult, total)
		positions := make(map[int]int, total)
		for i, repo := range reposToSync {
			rows[i] = SyncResult{Name: repo.repo.Name, OriginalIndex: repo.origIdx}
			positions[repo.origIdx] = i
		}

		stdin, _ := cmd.InOrStdin().(*os.File)
		stdout, _ := out.(*os.File)
		terminal := os.Getenv("TERM")
		interactive := stdin != nil && stdout != nil && term.IsTerminal(stdin.Fd()) && term.IsTerminal(stdout.Fd()) && terminal != "" && terminal != "dumb"
		var heading, success, warning, failure lipgloss.Style
		var panel syncPanelStyles
		if interactive && os.Getenv("NO_COLOR") == "" {
			style := lipgloss.NewRenderer(out).NewStyle()
			heading = style.Bold(true)
			success = style.Foreground(lipgloss.Color("#269A72"))
			warning = style.Foreground(lipgloss.Color("#AC7C16"))
			failure = style.Foreground(lipgloss.Color("#E65368"))
			// Fixed colors avoid a terminal background query during rendering.
			panel = syncPanelStyles{
				border: style.Foreground(lipgloss.Color("#756ACA")),
				header: style.Bold(true).Foreground(lipgloss.Color("#F5F3FF")).Background(lipgloss.Color("#453981")),
				hint:   style.Foreground(lipgloss.Color("#79869E")),
				accent: style.Bold(true).Foreground(lipgloss.Color("#008CA8")),
			}
		}

		repositories := "repositories"
		if total == 1 {
			repositories = "repository"
		}
		fmt.Fprintf(out, "%s · %s updates for %d %s\n\n", heading.Render("Sync"), activity, total, repositories)

		// Launch goroutines for each repo
		for _, ri := range reposToSync {
			go func(ri repoWithIndex) {
				repo := ri.repo

				result := SyncResult{
					Name:          repo.Name,
					OriginalIndex: ri.origIdx,
				}

				// Check if directory exists
				if _, err := os.Stat(repo.Path); os.IsNotExist(err) {
					result.Success = false
					result.Message = "directory not found"
					resultChan <- result
					return
				}

				// Get current branch using git rev-parse
				branchCmd := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD")
				branchCmd.Dir = repo.Path
				branchOutput, err := branchCmd.Output()
				result.Branch = strings.TrimSpace(string(branchOutput))
				if err != nil || result.Branch == "HEAD" {
					result.Branch = ""
				}

				// Check if branch is non-standard (not main, master)
				if result.Branch != "" && result.Branch != "main" && result.Branch != "master" {
					result.NonStandardBranch = true
				}

				// Run git fetch --all --prune
				gitCmd := exec.Command("git", "fetch", "--all", "--prune")
				gitCmd.Dir = repo.Path
				fetchOutput, err := gitCmd.CombinedOutput()
				if err != nil {
					result.Success = false
					result.Message = fmt.Sprintf("fetch failed: %s", string(fetchOutput))
					resultChan <- result
					return
				}

				// If pull flag is set, do git pull
				if pull {
					if result.Branch == "" {
						result.Warning = true
						result.Message = "cannot pull: detached HEAD state"
						resultChan <- result
						return
					}

					// Try git pull (simpler approach)
					pullCmd := exec.Command("git", "pull")
					pullCmd.Dir = repo.Path
					pullOutput, pullErr := pullCmd.CombinedOutput()

					if pullErr != nil {
						result.Warning = true
						result.Message = fmt.Sprintf("pull failed: %s", strings.TrimSpace(string(pullOutput)))
					} else {
						result.Success = true
						if strings.Contains(string(pullOutput), "Already up to date") {
							result.Message = "pulled (already up to date)"
						} else {
							result.Message = "pulled changes"
						}
					}
				} else {
					// Check for updates
					if result.Branch != "" {
						gitRevCmd := exec.Command("git", "rev-list", "--count", "HEAD..origin/"+result.Branch)
						gitRevCmd.Dir = repo.Path
						revOutput, revErr := gitRevCmd.Output()
						updatesCount := strings.TrimSpace(string(revOutput))
						result.Success = true
						switch {
						case revErr != nil || updatesCount == "":
							result.Message = "fetched (update status unknown)"
						case updatesCount == "0":
							result.Message = "fetched (already up to date)"
						default:
							result.Message = fmt.Sprintf("fetched (%s update(s) available)", updatesCount)
						}
					} else {
						result.Success = true
						result.Message = "fetched (detached HEAD)"
					}
				}

				// Update last sync time (thread-safe) using original index
				if result.Success || result.Warning {
					mu.Lock()
					cfg.Repositories[ri.origIdx].LastSync = &now
					mu.Unlock()
				}

				resultChan <- result
			}(ri)
		}

		var updates chan SyncResult
		var dashboardDone <-chan struct{}
		if total > 0 && interactive {
			if width, height, err := term.GetSize(stdout.Fd()); err == nil && width >= 20 && height >= 7 {
				// A copy of each result goes to the dashboard. It can stop reading
				// at any time without blocking the collector or losing any results.
				updates = make(chan SyncResult, total)
				model := newSyncDashboard(rows, positions, updates, activity, heading, success, warning, failure)
				model.width, model.height, model.panel = width, height, panel
				for i := range model.rows {
					model.rows[i].status = panel.accent.Render(model.rows[i].status)
				}
				dashboardDone = runSyncDashboard(stdin, stdout, model)
			}
		}
		for range total {
			result := <-resultChan
			rows[positions[result.OriginalIndex]] = result
			if updates != nil {
				updates <- result
			}
		}
		// Persist completed results before waiting for the user to close the dashboard.
		saveErr := config.Save(cfg)
		if updates != nil {
			close(updates)
			<-dashboardDone // The terminal must be restored before printing the report.
		}

		// Print the ordered results, with error details grouped below the summary.
		successCount := 0
		warningCount := 0
		failCount := 0
		tableRows := make([]syncTableRow, 0, len(rows))
		for _, result := range rows {
			tableRows = append(tableRows, syncResultRow(result, success, warning, failure))
			switch {
			case result.Success:
				successCount++
			case result.Warning:
				warningCount++
			default:
				failCount++
			}
		}
		if len(tableRows) > 0 {
			fmt.Fprintln(out, strings.Join(renderSyncTable(tableRows, 0, len(tableRows), 0, heading), "\n"))
		}

		// Print summary without counting warnings as completed operations.
		summary := []string{success.Render(fmt.Sprintf("%d %s", successCount, completed))}
		if warningCount > 0 {
			label := "warnings"
			if warningCount == 1 {
				label = "warning"
			}
			summary = append(summary, warning.Render(fmt.Sprintf("%d %s", warningCount, label)))
		}
		if failCount > 0 {
			summary = append(summary, failure.Render(fmt.Sprintf("%d failed", failCount)))
		}
		fmt.Fprintf(out, "\n%s · %s (%s)\n", heading.Render("Summary"), strings.Join(summary, " · "), time.Now().Format("15:04:05"))
		printSyncErrors(out, rows, heading)

		if saveErr != nil {
			return fmt.Errorf("failed to save config: %w", saveErr)
		}
		return nil
	},
}

func printSyncErrors(out io.Writer, results []SyncResult, heading lipgloss.Style) {
	printedHeading := false
	for _, result := range results {
		if result.Success {
			continue
		}
		if !printedHeading {
			fmt.Fprintf(out, "\n%s\n", heading.Render("The following errors occurred:"))
			printedHeading = true
		}
		message := strings.ReplaceAll(result.diagnostic(), "\n", "\n    ")
		fmt.Fprintf(out, "  • %s: %s\n", heading.Render(result.label()), message)
	}
}

func (r SyncResult) label() string {
	name := syncSingleLine(r.Name)
	if r.Branch != "" {
		name += " (" + syncSingleLine(r.Branch) + ")"
	}
	return name
}

func (r SyncResult) diagnostic() string {
	message := cleanSyncOutput(r.Message)
	if r.Success && r.NonStandardBranch {
		message += " [non-standard branch]"
	}
	return message
}

func cleanSyncOutput(s string) string {
	s = strings.ReplaceAll(ansi.Strip(s), "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimRight(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s), "\n")
}

func syncSingleLine(s string) string {
	return strings.NewReplacer("\n", " ", "\t", " ").Replace(cleanSyncOutput(s))
}

type syncDashboard struct {
	rows                          []syncTableRow
	positions                     map[int]int
	updates                       <-chan SyncResult
	stopped                       <-chan struct{}
	width, height, offset         int
	finished                      int
	done                          bool
	activity                      string
	panel                         syncPanelStyles
	heading, ok, warning, failure lipgloss.Style
}

type syncDashboardDone struct{}

func newSyncDashboard(rows []SyncResult, positions map[int]int, updates <-chan SyncResult, activity string, heading, ok, warning, failure lipgloss.Style) *syncDashboard {
	tableRows := make([]syncTableRow, len(rows))
	for i, row := range rows {
		tableRows[i] = syncTableRow{repository: syncSingleLine(row.Name), status: "· " + activity}
	}
	return &syncDashboard{
		rows: tableRows, positions: positions, updates: updates, activity: activity,
		heading: heading, ok: ok, warning: warning, failure: failure,
	}
}

func runSyncDashboard(in io.Reader, out io.Writer, model *syncDashboard) <-chan struct{} {
	stopped := make(chan struct{})
	model.stopped = stopped
	go func() {
		defer close(stopped)
		program := tea.NewProgram(model,
			tea.WithInput(in), tea.WithOutput(out), tea.WithAltScreen(),
			tea.WithoutSignalHandler(), tea.WithoutBracketedPaste(),
		)
		// In v1.3.10 this startup error occurs after the renderer starts,
		// but before Run installs its normal terminal shutdown path.
		if _, err := program.Run(); err != nil && strings.HasPrefix(err.Error(), "error creating cancelreader:") {
			_ = program.ReleaseTerminal()
		}
	}()
	return stopped
}

func (m *syncDashboard) waitForResult() tea.Cmd {
	return func() tea.Msg {
		select {
		case result, ok := <-m.updates:
			if ok {
				return result
			}
			return syncDashboardDone{}
		case <-m.stopped:
			return nil
		}
	}
}

func (m *syncDashboard) Init() tea.Cmd { return m.waitForResult() }

// Leave space for the title, frame, table header and rule, and scroll hint.
func (m *syncDashboard) viewportRows() int { return max(0, m.height-6) }

func (m *syncDashboard) maxOffset() int { return max(0, len(m.rows)-max(1, m.viewportRows())) }

func (m *syncDashboard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case syncDashboardDone:
		m.done = true
	case SyncResult:
		if i, exists := m.positions[msg.OriginalIndex]; exists {
			m.rows[i] = syncResultRow(msg, m.ok, m.warning, m.failure)
			m.finished++
		}
		return m, m.waitForResult()
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyMsg:
		if m.done && (msg.String() == "q" || msg.Type == tea.KeyEnter || msg.Type == tea.KeyCtrlC) {
			return m, tea.Quit
		}
		switch msg.Type {
		case tea.KeyUp:
			m.offset--
		case tea.KeyDown:
			m.offset++
		case tea.KeyPgUp:
			m.offset -= m.viewportRows()
		case tea.KeyPgDown:
			m.offset += m.viewportRows()
		case tea.KeyHome:
			m.offset = 0
		case tea.KeyEnd:
			m.offset = m.maxOffset()
		}
	}
	m.offset = min(max(m.offset, 0), m.maxOffset())
	return m, nil
}

func (m *syncDashboard) View() string {
	if m.width < 2 || m.height < 1 {
		return ""
	}
	// Keep one column free to avoid terminal auto-wrap.
	width := min(96, m.width-1)
	activity := "Fetch updates"
	if m.activity == "pulling" {
		activity = "Pull updates"
	}
	title := m.heading.Render(activity) + "  ·  " + m.panel.accent.Render(fmt.Sprintf("%d/%d complete", m.finished, len(m.rows)))
	showTable := m.viewportRows() > 0 && width >= 12
	quitHint := ""
	if m.done {
		quitHint = "q/Enter Close  ·  "
		if !showTable {
			title = quitHint + title
		}
	}
	lines := []string{ansi.Truncate(title, width, "…")}
	if showTable {
		end := min(len(m.rows), m.offset+m.viewportRows())
		table := renderSyncTable(m.rows, m.offset, end, width-4, lipgloss.Style{})
		lines = append(lines, m.panel.frame(table, width)...)
		if end > m.offset {
			hint := quitHint + fmt.Sprintf("%d–%d of %d  ·  ↑/↓ Scroll  ·  PgUp/PgDn  ·  Home/End", m.offset+1, end, len(m.rows))
			lines = append(lines, m.panel.hint.Render(ansi.Truncate(hint, width, "…")))
		}
	}
	return strings.Join(lines, "\n")
}

func init() {
	syncCmd.Flags().StringP("group", "g", "", "Sync only repositories in this group")
	syncCmd.Flags().BoolP("pull", "p", false, "Also pull (not just fetch)")
	rootCmd.AddCommand(syncCmd)
}
