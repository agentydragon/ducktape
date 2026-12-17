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

const (
	maxProgressBarWidth = 12
	minProgressBarWidth = 4
	progressBarGap      = 2
	tableColumnPadding  = 1
)

type progressTableColumn struct {
	header       string
	color        color.Color
	value        func(progressRow) string
	rightAligned bool
	paddingLeft  int
	width        int
}

type progressCategory struct {
	header    string
	color     color.Color
	count     func(progressRow) int
	pruneOnly bool
}

type progressRow struct {
	kind                                        itemKind
	total, eligible, kept, needsReview, removed int
}

// Shared by the table and bar so category order, counts, and colors stay aligned.
var progressCategories = [...]progressCategory{
	{header: "Eligible", color: eligibleColor, count: func(row progressRow) int { return row.eligible }},
	{header: "Kept", color: keptColor, count: func(row progressRow) int { return row.kept }},
	{header: "Review", color: reviewColor, count: func(row progressRow) int { return row.needsReview }},
	{header: "Removed", color: removedColor, count: func(row progressRow) int { return row.removed }, pruneOnly: true},
}

func (r progressRow) scanned() int {
	var scanned int
	for _, category := range progressCategories {
		scanned += category.count(r)
	}
	return scanned
}

func (r progressRow) renderBar(width int, colors bool) string {
	if width <= 0 || r.total <= 0 {
		return ""
	}
	bar := progress.New(
		progress.WithFillCharacters('━', '─'),
		progress.WithoutPercentage(),
		progress.WithColorFunc(func(_ float64, current float64) color.Color {
			if !colors {
				return nil
			}
			cell := int(math.Round(current * float64(width)))
			var scanned int
			var lastColor color.Color
			for _, category := range progressCategories {
				count := category.count(r)
				if count > 0 {
					lastColor = category.color
				}
				scanned += count
				if cell < scanned*width/r.total {
					return category.color
				}
			}
			return lastColor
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
				kind: kind, total: row.total, eligible: row.eligibleRemaining(),
				kept: row.verdicts[keep], needsReview: row.verdicts[review], removed: row.removals[removed],
			})
		}
	}
	return frame
}

func (f progressFrame) tableColumns(countWidth, barWidth int, colors bool) []progressTableColumn {
	columns := []progressTableColumn{
		{value: func(row progressRow) string { return string(row.kind) }},
		{
			header: "Inspected", value: func(row progressRow) string { return fmt.Sprintf("%d/%d", row.scanned(), row.total) },
			rightAligned: true, paddingLeft: tableColumnPadding, width: countWidth + tableColumnPadding,
		},
	}
	for _, category := range progressCategories {
		if category.pruneOnly && !f.prune {
			continue
		}
		category := category
		columns = append(columns, progressTableColumn{
			header: category.header, color: category.color,
			value:        func(row progressRow) string { return strconv.Itoa(category.count(row)) },
			rightAligned: true, paddingLeft: tableColumnPadding,
		})
	}
	if barWidth > 0 {
		columns = append(columns, progressTableColumn{
			value:       func(row progressRow) string { return row.renderBar(barWidth, colors) },
			paddingLeft: progressBarGap,
		})
	}
	return columns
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
		countWidth = max(
			countWidth,
			len(fmt.Sprintf("%d/%d", row.total, row.total)),
			len(fmt.Sprintf("%d/%d", row.scanned(), row.total)),
		)
	}
	makeTable := func(barWidth int) string {
		columns := f.tableColumns(countWidth, barWidth, colors)
		headers := make([]string, len(columns))
		for i, column := range columns {
			headers[i] = column.header
		}
		t := table.New().Border(lipgloss.HiddenBorder()).BorderTop(false).BorderBottom(false).
			BorderLeft(false).BorderRight(false).BorderHeader(false).BorderColumn(false).
			Headers(headers...).StyleFunc(func(row, col int) lipgloss.Style {
			if col < 0 || col >= len(columns) {
				return style
			}
			column := columns[col]
			cell := style
			if row == table.HeaderRow {
				cell = subtle
				if colors && column.color != nil {
					cell = style.Foreground(column.color)
				}
			}
			if column.rightAligned {
				cell = cell.Align(lipgloss.Right)
			}
			if column.paddingLeft > 0 {
				cell = cell.PaddingLeft(column.paddingLeft)
			}
			if column.width > 0 {
				cell = cell.Width(column.width)
			}
			return cell
		})
		for _, row := range f.rows {
			cells := make([]string, len(columns))
			for i, column := range columns {
				cells[i] = column.value(row)
			}
			t.Row(cells...)
		}
		return t.String()
	}
	if len(f.rows) > 0 {
		content := makeTable(0)
		barWidth := min(maxProgressBarWidth, width-lipgloss.Width(content)-progressBarGap)
		if barWidth >= minProgressBarWidth {
			lines = append(lines, makeTable(barWidth))
		} else {
			for _, row := range f.rows {
				count := fmt.Sprintf("%d/%d", row.scanned(), row.total)
				line := fmt.Sprintf("%s %s · %d eligible", row.kind, count, row.eligible)
				if f.prune {
					line += fmt.Sprintf(" · %d removed", row.removed)
				}
				barWidth := min(maxProgressBarWidth, width-lipgloss.Width(line)-progressBarGap)
				if barWidth >= minProgressBarWidth && row.total > 0 {
					line += strings.Repeat(" ", progressBarGap) + row.renderBar(barWidth, colors)
				}
				lines = append(lines, style.MaxWidth(width).Render(line))
			}
		}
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
