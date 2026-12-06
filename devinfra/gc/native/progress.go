package main

import (
	"fmt"
	"image/color"
	"math"
	"os"
	"strings"

	"charm.land/bubbles/v2/progress"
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

func (r progressRow) renderBar(width int, colors bool) string {
	if width <= 0 || r.total <= 0 {
		return ""
	}
	removedCount := min(r.removed, r.eligible)
	keptEnd := r.kept * width / r.total
	removedEnd := (r.kept + removedCount) * width / r.total
	eligibleEnd := (r.kept + r.eligible) * width / r.total
	bar := progress.New(
		progress.WithFillCharacters('━', '─'),
		progress.WithoutPercentage(),
		progress.WithColorFunc(func(_ float64, current float64) color.Color {
			if !colors {
				return nil
			}
			cell := int(math.Round(current * float64(width)))
			switch {
			case cell < keptEnd:
				return lipgloss.BrightBlack
			case cell < removedEnd:
				return lipgloss.Green
			case cell < eligibleEnd:
				return lipgloss.Cyan
			default:
				return lipgloss.Yellow
			}
		}),
	)
	bar.SetWidth(width)
	bar.EmptyColor = nil
	if colors {
		bar.EmptyColor = lipgloss.BrightBlack
	}

	// Preserve the existing cumulative floor rounding: Bubbles rounds the
	// filled width, so pass it the already-rounded number of visible cells.
	filled := min(width, r.scanned()*width/r.total)
	return bar.ViewAs(float64(filled) / float64(width))
}

type progressFrame struct {
	title      string
	prune      bool
	rows       []progressRow
	space      string
	activities []string
}

var progressKinds = [...]itemKind{bazelBases, gitWorktrees, gitBranches, gitForeignClones, repoCacheEntries}

// Copy the counts so the renderer can redraw on resize independently of the
// cleanup coordinator updating its report.
func (r *baseReport) progressFrame(title string) progressFrame {
	frame := progressFrame{title: title, prune: r.prune}
	for _, kind := range progressKinds {
		row, ok := r.rows[kind]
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
	heading, subtle := style, style
	colors := os.Getenv("NO_COLOR") == ""
	if colors {
		heading, subtle = style.Bold(true), style.Faint(true)
	}
	title := f.title
	for _, activity := range f.activities {
		next := title + " · " + activity
		if lipgloss.Width(next) <= width {
			title = next
		}
	}
	lines = append(lines, heading.MaxWidth(width).Render(title))
	nameWidth := 12
	for _, row := range f.rows {
		nameWidth = max(nameWidth, len(row.kind))
	}
	wide := width >= nameWidth+46
	if wide && len(f.rows) > 0 {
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
			line += "  " + row.renderBar(barWidth, colors)
		}
		lines = append(lines, style.MaxWidth(width).Render(line))
	}
	if f.space != "" {
		lines = append(lines, lipgloss.NewStyle().MaxWidth(width).Render(f.space))
	}
	return strings.Join(lines, "\n")
}

type stopProgressMsg struct{}

type progressModel struct {
	frame   progressFrame
	frames  <-chan progressFrame
	width   int
	stopped bool
}

func (m progressModel) nextFrame() tea.Msg {
	if frame, ok := <-m.frames; ok {
		return frame
	}
	return stopProgressMsg{}
}

func (m progressModel) Init() tea.Cmd { return m.nextFrame }

func (m progressModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch update := message.(type) {
	case tea.WindowSizeMsg:
		m.width = update.Width
	case progressFrame:
		m.frame = update
		return m, m.nextFrame
	case stopProgressMsg:
		m.stopped = true
		return m, tea.Quit
	}
	return m, nil
}

func (m progressModel) View() tea.View {
	var content string
	if !m.stopped && m.width > 1 {
		content = m.frame.render(m.width - 1)
	}
	view := tea.NewView(content)
	view.DisableBracketedPasteMode = true
	return view
}

type terminalProgress struct {
	frames chan progressFrame
	done   <-chan error
}

// Only the reporting loop publishes. Bubble Tea reads the latest snapshot
// through a command, so rendering cannot hold up the cleanup loop.
func (p *terminalProgress) publish(frame progressFrame) {
	select {
	case <-p.frames:
	default:
	}
	p.frames <- frame
}

func (r *baseReport) liveFrame(stopping bool) progressFrame {
	if stopping {
		if r.activeRemovals > 0 {
			return r.progressFrame("Finishing current removal")
		}
		return r.progressFrame("Stopping workspace cleanup")
	}
	frame := r.progressFrame("Workspace cleanup")
	if r.cacheLockSkips > 0 {
		frame.activities = append(frame.activities, "Cache skipped (lock busy)")
	}
	if r.checkingPRs > 0 {
		frame.activities = append(frame.activities, "Checking GitHub PRs")
	}
	if r.cacheActivity != "" {
		frame.activities = append(frame.activities, r.cacheActivity)
	}
	return frame
}

func (r *baseReport) progress(stopping bool) {
	if r.live != nil {
		r.live.publish(r.liveFrame(stopping))
		return
	}

	// Start on the first progress tick so quick commands skip the live panel.
	// Detailed output streams directly to stdout and stays in scrollback.
	if r.showAll {
		return
	}
	output := r.progressTerminal()
	if output == nil {
		return
	}
	width, _, _ := term.GetSize(int(output.Fd()))
	frames := make(chan progressFrame, 1)
	model := progressModel{frame: r.liveFrame(stopping), frames: frames, width: width}
	program := tea.NewProgram(model, tea.WithOutput(output), tea.WithInput(nil), tea.WithoutSignalHandler())
	done := make(chan error, 1)
	r.live = &terminalProgress{frames: frames, done: done}
	go func() {
		_, err := program.Run()
		done <- err
	}()
}

func (r *baseReport) progressTerminal() *os.File {
	if output, ok := r.progressOut.(*os.File); ok && os.Getenv("TERM") != "dumb" && term.IsTerminal(int(output.Fd())) {
		return output
	}
	return nil
}

func (r *baseReport) stopProgress() {
	if r.live == nil {
		return
	}
	// Let Bubble Tea erase its live view before ordinary terminal output resumes.
	close(r.live.frames)
	if err := <-r.live.done; err != nil {
		r.log.Warn("terminal progress", "error", err)
	}
	r.live = nil
}
