package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/dustin/go-humanize"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

type filesystemUsage struct {
	device uint64
	path   string
	before uint64
}

type gitReportRow struct {
	total    int
	verdicts map[verdict]int
	removals map[removalStatus]int
}

func (r gitReportRow) scanned() int {
	return r.verdicts[candidate] + r.verdicts[keep] + r.verdicts[review]
}

type baseReport struct {
	out         io.Writer
	progressOut io.Writer
	log         *slog.Logger
	logPath     string
	total       int
	verdicts    map[verdict]int
	removals    map[removalStatus]int
	filesystems []filesystemUsage
	showAll     bool
	sizes       bool
	prune       bool
	terminalFD  int
	liveLines   int
	showBases   bool
	gitRows     map[itemKind]gitReportRow
	checkingPRs bool
	warnings    []string
}

func newReport(out, progress io.Writer, prune, showAll, sizes bool, locations []baseLocation) *baseReport {
	report := &baseReport{
		out: out, progressOut: progress, prune: prune, showAll: showAll, sizes: sizes,
		total: len(locations), verdicts: map[verdict]int{}, removals: map[removalStatus]int{},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)), terminalFD: -1,
		showBases: true, gitRows: map[itemKind]gitReportRow{},
	}
	if file, ok := progress.(*os.File); ok && os.Getenv("TERM") != "dumb" && term.IsTerminal(int(file.Fd())) {
		report.terminalFD = int(file.Fd())
	}
	if prune {
		paths := make([]string, 0, len(locations))
		for _, location := range locations {
			paths = append(paths, location.path)
		}
		report.filesystems = measureFilesystems(paths)
	}
	return report
}

func (r *baseReport) openLog(home string) (*os.File, error) {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		state = filepath.Join(home, ".local", "state")
	}
	dir := filepath.Join(state, "workspace-gc")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(dir, "run-*.log")
	if err != nil {
		return nil, err
	}
	r.logPath = file.Name()
	r.log = slog.New(slog.NewTextHandler(file, nil))
	return file, nil
}

func measureFilesystems(paths []string) []filesystemUsage {
	var filesystems []filesystemUsage
	seen := map[uint64]bool{}
	seenParents := map[string]bool{}
	for _, path := range paths {
		parent := filepath.Dir(path)
		if seenParents[parent] {
			continue
		}
		seenParents[parent] = true
		var stat unix.Stat_t
		if err := unix.Stat(parent, &stat); err != nil || seen[stat.Dev] {
			continue
		}
		if available, ok := availableBytes(parent); ok {
			seen[stat.Dev] = true
			filesystems = append(filesystems, filesystemUsage{device: stat.Dev, path: parent, before: available})
		}
	}
	return filesystems
}

func availableBytes(path string) (uint64, bool) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, false
	}
	blockSize := stat.Frsize
	if blockSize <= 0 {
		blockSize = stat.Bsize
	}
	return stat.Bavail * uint64(blockSize), true
}

func (r *baseReport) spaceChanges() string {
	if len(r.filesystems) == 0 {
		return "free-space change unavailable"
	}
	var measurements []string
	for _, fs := range r.filesystems {
		now, ok := availableBytes(fs.path)
		change := "unavailable"
		if ok && now < fs.before {
			change = "-" + humanize.IBytes(fs.before-now)
		} else if ok {
			change = "+" + humanize.IBytes(now-fs.before)
		}
		if len(r.filesystems) > 1 {
			change += " at " + strconv.Quote(fs.path)
		}
		measurements = append(measurements, change)
	}
	return "observed free-space change " + strings.Join(measurements, ", ")
}

func (r *baseReport) warn(message string) {
	if len(r.warnings) < 3 {
		r.warnings = append(r.warnings, message)
	}
}

func (r *baseReport) inspected(ctx context.Context, finding baseFinding) {
	r.verdicts[finding.verdict]++
	r.log.Info("inspected output base", "path", finding.location.path, "workspace", finding.workspace,
		"verdict", finding.verdict, "reason", finding.reason)
	if finding.verdict == review {
		r.warn(fmt.Sprintf("Review %q: %s", finding.location.path, finding.reason))
	}
	if r.showAll {
		r.clearLine()
		fmt.Fprintf(r.out, "%s %q: %s\n", finding.verdict, finding.location.path, finding.reason)
	}
	// Exact sizing can be much slower than inspection. It runs only in
	// preview when explicitly requested.
	if r.sizes && finding.verdict == candidate {
		r.clearLine()
		size, err := exec.CommandContext(ctx, "du", "-sx", "-B1", "--", finding.location.path).Output()
		amount, _, _ := strings.Cut(string(size), "\t")
		if n, parseErr := strconv.ParseUint(amount, 10, 64); err == nil && parseErr == nil {
			fmt.Fprintf(r.out, "%s allocated in %q\n", humanize.IBytes(n), finding.location.path)
		} else {
			r.warn(fmt.Sprintf("Size unavailable for %q", finding.location.path))
		}
	}
}

func (r *baseReport) finished(result removalResult) {
	r.removals[result.status]++
	r.log.Info("output base cleanup", "path", result.path, "status", result.status, "reason", result.reason, "quarantine", result.trash)
	if result.status != removed {
		message := fmt.Sprintf("%s %q: %s", result.status, result.path, result.reason)
		if result.trash != "" {
			message += fmt.Sprintf(" (%q)", result.trash)
		}
		r.warn(message)
	}
	if r.showAll {
		r.clearLine()
		fmt.Fprintf(r.out, "%s %q\n", result.status, result.path)
	}
}

func (r *baseReport) summary() string {
	scanned := r.verdicts[candidate] + r.verdicts[keep] + r.verdicts[review]
	return fmt.Sprintf("Bazel bases %d/%d inspected · %d eligible · %d kept · %d review",
		scanned, r.total, r.verdicts[candidate], r.verdicts[keep], r.verdicts[review])
}

func (r *baseReport) cleanupSummary() string {
	return fmt.Sprintf("%d removed · %d skipped · %d awaiting recovery · %d failed",
		r.removals[removed], r.removals[skipped], r.removals[pending], r.removals[failed])
}

func (r *baseReport) addGitInventory(inventory gitInventory) {
	seen := map[uint64]bool{}
	for _, fs := range r.filesystems {
		seen[fs.device] = true
	}
	for _, fs := range inventory.filesystems {
		if !seen[fs.device] {
			r.filesystems = append(r.filesystems, fs)
		}
	}
	r.gitRows[inventory.kind] = gitReportRow{
		total: inventory.total, verdicts: map[verdict]int{}, removals: map[removalStatus]int{},
	}
}

func (r *baseReport) gitInspected(item gitFinding) {
	r.gitRows[item.kind].verdicts[item.verdict]++
	r.log.Info("inspected Git item", "kind", item.kind, "item", item.item, "verdict", item.verdict, "reason", item.reason)
	if item.verdict == review {
		r.warn(fmt.Sprintf("Review %s %q: %s", strings.ToLower(string(item.kind)), item.item, item.reason))
	}
	if r.showAll {
		r.clearLine()
		fmt.Fprintf(r.out, "%s %s %q: %s\n", item.kind, item.verdict, item.item, item.reason)
	}
}

func (r *baseReport) gitFinished(item gitOutcome) {
	r.gitRows[item.kind].removals[item.status]++
	r.log.Info("Git cleanup", "kind", item.kind, "item", item.item, "status", item.status, "reason", item.reason)
	if item.status != removed || item.reason != "" {
		r.warn(fmt.Sprintf("%s %q: %s", item.status, item.item, item.reason))
	}
	if r.showAll {
		r.clearLine()
		fmt.Fprintf(r.out, "%s %s %q\n", item.kind, item.status, item.item)
	}
}

func (r *baseReport) failures() int {
	count := r.removals[failed] + r.removals[pending]
	for _, row := range r.gitRows {
		count += row.removals[failed]
	}
	return count
}

func (r *baseReport) progress(stopping bool) {
	if r.terminalFD < 0 {
		return
	}
	width, _, err := term.GetSize(r.terminalFD)
	if err != nil || width < 2 {
		return
	}
	r.clearLine()
	title := "Workspace cleanup"
	if stopping {
		title = "Stopping workspace cleanup"
	}
	frame := r.progressFrameWithTitle(width-1, title)
	lipgloss.Fprint(r.progressOut, frame)
	r.liveLines = strings.Count(frame, "\n") + 1
}

func (r *baseReport) progressFrameWithTitle(width int, title string) string {
	var lines []string
	if r.checkingPRs {
		title += " · checking GitHub PRs"
	}
	lines = append(lines, lipgloss.NewStyle().Bold(true).MaxWidth(width).Render(title))
	wide := width >= 62
	if wide {
		header := fmt.Sprintf("%-12s %10s %8s %6s %8s", "", "Inspected", "Eligible", "Kept", "Review")
		if r.prune {
			header += "  Removed"
		}
		lines = append(lines, lipgloss.NewStyle().Faint(true).Render(header))
	}
	for _, kind := range []itemKind{bazelBases, gitWorktrees, gitBranches} {
		row, ok := r.gitRows[kind]
		if kind == bazelBases && r.showBases {
			row, ok = gitReportRow{total: r.total, verdicts: r.verdicts, removals: r.removals}, true
		}
		if !ok {
			continue
		}
		count := fmt.Sprintf("%d/%d", row.scanned(), row.total)
		if wide {
			line := fmt.Sprintf("%-12s %10s %8d %6d %8d", kind, count, row.verdicts[candidate], row.verdicts[keep], row.verdicts[review])
			if r.prune {
				line += fmt.Sprintf(" %8d", row.removals[removed])
			}
			if width >= 80 && row.total > 0 {
				done := min(10, row.scanned()*10/row.total)
				bar := lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Render(strings.Repeat("━", done))
				line += "  " + bar + strings.Repeat("─", 10-done)
			}
			lines = append(lines, line)
		} else {
			line := fmt.Sprintf("%s %s · %d eligible", kind, count, row.verdicts[candidate])
			if r.prune {
				line += fmt.Sprintf(" · %d removed", row.removals[removed])
			}
			lines = append(lines, lipgloss.NewStyle().MaxWidth(width).Render(line))
		}
	}
	if r.prune && r.tracksSpace() {
		lines = append(lines, lipgloss.NewStyle().MaxWidth(width).Render(r.spaceChanges()))
	}
	return strings.Join(lines, "\n")
}

func (r *baseReport) clearLine() {
	for i := 0; i < r.liveLines; i++ {
		if i > 0 {
			fmt.Fprint(r.progressOut, "\x1b[1A")
		}
		fmt.Fprint(r.progressOut, "\r\x1b[2K")
	}
	r.liveLines = 0
}

func (r *baseReport) tracksSpace() bool {
	_, worktrees := r.gitRows[gitWorktrees]
	return r.showBases || worktrees
}

func (r *baseReport) finish(interrupted bool) {
	r.clearLine()
	if output, ok := r.out.(*os.File); ok && os.Getenv("TERM") != "dumb" && term.IsTerminal(int(output.Fd())) {
		if width, _, err := term.GetSize(int(output.Fd())); err == nil && width > 1 {
			title := "Workspace cleanup complete"
			if interrupted {
				title = "Workspace cleanup interrupted"
			}
			lipgloss.Fprintln(output, r.progressFrameWithTitle(width-1, title))
			skippedCount, pendingCount, failedCount := r.removals[skipped], r.removals[pending], r.removals[failed]
			for _, row := range r.gitRows {
				skippedCount += row.removals[skipped]
				failedCount += row.removals[failed]
			}
			if skippedCount+pendingCount+failedCount > 0 {
				fmt.Fprintf(r.out, "%d skipped · %d awaiting recovery · %d failed\n", skippedCount, pendingCount, failedCount)
			}
			r.printDetails()
			return
		}
	}
	if interrupted {
		fmt.Fprintln(r.out, "Interrupted.")
	}
	if r.showBases {
		fmt.Fprintln(r.out, r.summary())
		if r.prune {
			fmt.Fprintln(r.out, r.cleanupSummary())
		}
	}
	for _, kind := range []itemKind{gitWorktrees, gitBranches} {
		if row, ok := r.gitRows[kind]; ok {
			fmt.Fprintf(r.out, "%s %d/%d inspected · %d eligible · %d kept · %d review",
				kind, row.scanned(), row.total, row.verdicts[candidate], row.verdicts[keep], row.verdicts[review])
			if r.prune {
				fmt.Fprintf(r.out, " · %d removed · %d skipped · %d failed", row.removals[removed], row.removals[skipped], row.removals[failed])
			}
			fmt.Fprintln(r.out)
		}
	}
	if r.prune && r.tracksSpace() {
		fmt.Fprintln(r.out, r.spaceChanges())
	}
	r.printDetails()
}

func (r *baseReport) printDetails() {
	for _, warning := range r.warnings {
		fmt.Fprintln(r.out, warning)
	}
	if r.logPath != "" {
		fmt.Fprintf(r.out, "Details in %s\n", r.logPath)
	}
}
