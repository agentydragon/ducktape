package main

import (
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"golang.org/x/term"
)

type progressRow struct {
	kind                                        itemKind
	total, eligible, kept, needsReview, removed int
}

func (r progressRow) scanned() int {
	return r.eligible + r.kept + r.needsReview
}

type progressFrame struct {
	title string
	prune bool
	rows  []progressRow
	space string
}

// Copy the counts so the renderer can redraw on resize independently of the
// cleanup coordinator updating its report.
func (r *baseReport) progressFrame(title string) progressFrame {
	if r.checkingPRs > 0 {
		title += " · checking GitHub PRs"
	}
	frame := progressFrame{title: title, prune: r.prune}
	for _, kind := range []itemKind{bazelBases, gitWorktrees, gitBranches, gitForeignClones, repoCacheEntries} {
		row, ok := r.rows[kind]
		if kind == bazelBases && r.showBases {
			row, ok = reportRow{total: r.total, verdicts: r.verdicts, removals: r.removals}, true
		}
		if ok {
			frame.rows = append(frame.rows, progressRow{
				kind: kind, total: row.total, eligible: row.verdicts[candidate],
				kept: row.verdicts[keep], needsReview: row.verdicts[review], removed: row.removals[removed],
			})
		}
	}
	if r.prune && r.tracksSpace() {
		frame.space = r.spaceChanges()
	}
	return frame
}

func (f progressFrame) render(width int) string {
	var lines []string
	style := lipgloss.NewStyle()
	heading, subtle, filledBar := style, style, style
	if os.Getenv("NO_COLOR") == "" {
		heading, subtle = style.Bold(true), style.Faint(true)
		filledBar = style.Foreground(lipgloss.Color("6"))
	}
	lines = append(lines, heading.MaxWidth(width).Render(f.title))
	nameWidth := 12
	for _, row := range f.rows {
		nameWidth = max(nameWidth, len(row.kind))
	}
	wide := width >= nameWidth+46
	if wide {
		header := fmt.Sprintf("%-*s %10s %8s %6s %8s", nameWidth, "", "Inspected", "Eligible", "Kept", "Review")
		if f.prune {
			header += "  Removed"
		}
		lines = append(lines, subtle.Render(header))
	}
	for _, row := range f.rows {
		count := fmt.Sprintf("%d/%d", row.scanned(), row.total)
		var line string
		if wide {
			line = fmt.Sprintf("%-*s %10s %8d %6d %8d", nameWidth, row.kind, count, row.eligible, row.kept, row.needsReview)
			if f.prune {
				line += fmt.Sprintf(" %8d", row.removed)
			}
		} else {
			line = fmt.Sprintf("%s %s · %d eligible", row.kind, count, row.eligible)
			if f.prune {
				line += fmt.Sprintf(" · %d removed", row.removed)
			}
		}
		barWidth := min(12, width-lipgloss.Width(line)-2)
		if barWidth >= 4 && row.total > 0 {
			done := min(barWidth, row.scanned()*barWidth/row.total)
			line += "  " + filledBar.Render(strings.Repeat("━", done)) + strings.Repeat("─", barWidth-done)
		}
		lines = append(lines, style.MaxWidth(width).Render(line))
	}
	if f.space != "" {
		lines = append(lines, lipgloss.NewStyle().MaxWidth(width).Render(f.space))
	}
	return strings.Join(lines, "\n")
}

type progressModel struct {
	frame progressFrame
	width int
}

func (m progressModel) Init() tea.Cmd { return nil }

func (m progressModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch update := message.(type) {
	case tea.WindowSizeMsg:
		m.width = update.Width
	case progressFrame:
		m.frame = update
	}
	return m, nil
}

func (m progressModel) View() tea.View {
	var content string
	if m.width > 1 {
		content = m.frame.render(m.width - 1)
	}
	view := tea.NewView(content)
	// A resize can reflow an inline view into scrollback. The alternate
	// screen gives the renderer its own surface and preserves prior output.
	view.AltScreen = true
	view.DisableBracketedPasteMode = true
	return view
}

type terminalProgress struct {
	program *tea.Program
	done    <-chan error
}

func (r *baseReport) progress(stopping bool) {
	title := "Workspace cleanup"
	if stopping {
		title = "Stopping workspace cleanup"
	}
	if r.live != nil {
		r.live.program.Send(r.progressFrame(title))
		return
	}

	// Start on the first progress tick so quick commands don't flash a screen.
	// Detailed output streams directly to stdout and stays in scrollback.
	output, ok := r.progressOut.(*os.File)
	if r.showAll || r.sizes || !ok || os.Getenv("TERM") == "dumb" || !term.IsTerminal(int(output.Fd())) {
		return
	}
	width, _, _ := term.GetSize(int(output.Fd()))
	model := progressModel{frame: r.progressFrame(title), width: width}
	program := tea.NewProgram(model, tea.WithOutput(output), tea.WithInput(nil), tea.WithoutSignalHandler())
	done := make(chan error, 1)
	r.live = &terminalProgress{program: program, done: done}
	go func() {
		_, err := program.Run()
		done <- err
	}()
}

func (r *baseReport) stopProgress() {
	if r.live == nil {
		return
	}
	// Send waits for the event loop even if it has not started yet.
	r.live.program.Send(tea.Quit())
	if err := <-r.live.done; err != nil {
		r.log.Warn("terminal progress", "error", err)
	}
	r.live = nil
}
