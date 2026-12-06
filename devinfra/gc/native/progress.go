package main

import (
	"fmt"
	"image/color"
	"math"
	"os"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/progress"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"golang.org/x/term"
)

const (
	keptColor     = lipgloss.Blue
	removedColor  = lipgloss.Green
	eligibleColor = lipgloss.Cyan
	reviewColor   = lipgloss.Yellow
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
				return keptColor
			case cell < removedEnd:
				return removedColor
			case cell < eligibleEnd:
				return eligibleColor
			default:
				return reviewColor
			}
		}),
	)
	bar.SetWidth(width)
	bar.EmptyColor = nil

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
	countWidth := len("Inspected")
	for _, row := range f.rows {
		// Reserve room for the completed count so the columns stay put while scanning.
		countWidth = max(countWidth, len(strconv.Itoa(row.total))*2+1, len(fmt.Sprintf("%d/%d", row.scanned(), row.total)))
	}
	headers := []string{"", "Inspected", "Eligible", "Kept", "Review"}
	if f.prune {
		headers = append(headers, "Removed")
	}
	makeTable := func(barWidth int) string {
		t := table.New().Border(lipgloss.HiddenBorder()).BorderTop(false).BorderBottom(false).
			BorderLeft(false).BorderRight(false).BorderHeader(false).BorderColumn(false).
			Headers(headers...).StyleFunc(func(row, col int) lipgloss.Style {
			cell := style
			if row == table.HeaderRow {
				cell = subtle
				if colors && col < len(headers) {
					switch headers[col] {
					case "Eligible":
						cell = style.Foreground(eligibleColor)
					case "Kept":
						cell = style.Foreground(keptColor)
					case "Review":
						cell = style.Foreground(reviewColor)
					case "Removed":
						cell = style.Foreground(removedColor)
					}
				}
			}
			if col > 0 {
				cell = cell.Align(lipgloss.Right).PaddingLeft(1)
			}
			if col == 1 {
				cell = cell.Width(countWidth + 1)
			}
			if col == len(headers) {
				cell = cell.Align(lipgloss.Left).PaddingLeft(2)
			}
			return cell
		})
		if barWidth > 0 {
			t.Headers(append(headers, "")...)
		}
		for _, row := range f.rows {
			cells := []string{
				string(row.kind), fmt.Sprintf("%d/%d", row.scanned(), row.total),
				strconv.Itoa(row.eligible), strconv.Itoa(row.kept), strconv.Itoa(row.needsReview),
			}
			if f.prune {
				cells = append(cells, strconv.Itoa(row.removed))
			}
			if barWidth > 0 {
				cells = append(cells, row.renderBar(barWidth, colors))
			}
			t.Row(cells...)
		}
		return t.String()
	}
	if len(f.rows) > 0 {
		content := makeTable(0)
		barWidth := min(12, width-lipgloss.Width(content)-2)
		if barWidth >= 4 {
			lines = append(lines, makeTable(barWidth))
		} else {
			for _, row := range f.rows {
				count := fmt.Sprintf("%d/%d", row.scanned(), row.total)
				line := fmt.Sprintf("%s %s · %d eligible", row.kind, count, row.eligible)
				if f.prune {
					line += fmt.Sprintf(" · %d removed", row.removed)
				}
				barWidth := min(12, width-lipgloss.Width(line)-2)
				if barWidth >= 4 && row.total > 0 {
					line += "  " + row.renderBar(barWidth, colors)
				}
				lines = append(lines, style.MaxWidth(width).Render(line))
			}
		}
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
