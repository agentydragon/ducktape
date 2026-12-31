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
	"golang.org/x/term"
)

type reportRow struct {
	total    int
	verdicts map[verdict]int
	removals map[removalStatus]int
}

func (r reportRow) scanned() int {
	return r.verdicts[candidate] + r.verdicts[keep] + r.verdicts[review]
}

func (r reportRow) eligibleRemaining() int {
	// Keep completed removals in their own displayed category.
	return max(0, r.verdicts[candidate]-r.removals[removed])
}

type baseReport struct {
	out                 io.Writer
	progressOut         io.Writer
	log                 *slog.Logger
	logPath             string
	showAll             bool
	sizes               bool
	prune               bool
	live                *terminalProgress
	rows                map[itemKind]reportRow
	sizeQueue           []string
	checkingPRs         int
	cacheActivity       string
	cacheLockSkips      int
	activeRemovals      int
	deleteForeignClones bool
	skippedScans        []error
	warnings            []string
	logOpenFailure      string
	cleanupFallback     []string
}

func newReport(out, progress io.Writer, prune, showAll, sizes bool) *baseReport {
	report := &baseReport{
		out: out, progressOut: progress, prune: prune, showAll: showAll, sizes: sizes,
		log: slog.New(slog.NewTextHandler(io.Discard, nil)), rows: map[itemKind]reportRow{},
	}
	report.addInventory(bazelBases, 0)
	return report
}

func stateDirectory(home string) string {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "workspace-gc")
}

func (r *baseReport) openLog(home string) (*os.File, error) {
	dir := stateDirectory(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.logUnavailable(err)
		return nil, err
	}
	file, err := os.CreateTemp(dir, "run-*.log")
	if err != nil {
		r.logUnavailable(err)
		return nil, err
	}
	r.logPath = file.Name()
	r.log = slog.New(slog.NewTextHandler(file, nil))
	return file, nil
}

func (r *baseReport) warn(message string) {
	if len(r.warnings) < 3 {
		r.warnings = append(r.warnings, message)
	}
}

func (r *baseReport) logUnavailable(err error) {
	r.logOpenFailure = "Cannot open detail log: " + err.Error()
}

// Keep cleanup failures visible when the detail log is unavailable.
func (r *baseReport) warnCleanup(item string, status removalStatus, reason, trash string) {
	message := fmt.Sprintf("%s %q: %s", status, item, reason)
	if trash != "" {
		message += fmt.Sprintf(" (%q)", trash)
	}
	if r.logOpenFailure != "" {
		r.cleanupFallback = append(r.cleanupFallback, message)
		return
	}
	r.warn(message)
}

func (kind itemKind) detailPrefix() string {
	if kind == bazelBases {
		return ""
	}
	return string(kind) + " "
}

func (r *baseReport) recordInspection(kind itemKind, item string, v verdict, reason string) {
	r.rows[kind].verdicts[v]++
	if v == review {
		prefix := strings.ToLower(kind.detailPrefix())
		if kind == repoCacheEntries {
			prefix += "entry "
		}
		r.warn(fmt.Sprintf("Review %s%q: %s", prefix, item, reason))
	}
	if r.showAll {
		fmt.Fprintf(r.out, "%s%s %q: %s\n", kind.detailPrefix(), v, item, reason)
	}
}

func (r *baseReport) recordRemoval(kind itemKind, item string, status removalStatus) {
	r.rows[kind].removals[status]++
	if r.showAll {
		fmt.Fprintf(r.out, "%s%s %q\n", kind.detailPrefix(), status, item)
	}
}

func (r *baseReport) queueSize(ctx context.Context, path string, v verdict) {
	if r.sizes && v == candidate && ctx.Err() == nil {
		r.sizeQueue = append(r.sizeQueue, path)
	}
}

func (r *baseReport) inspected(ctx context.Context, finding baseFinding) {
	r.log.Info("inspected output base", "path", finding.location.path, "workspace", finding.workspace,
		"verdict", finding.verdict, "reason", finding.reason)
	r.recordInspection(bazelBases, finding.location.path, finding.verdict, finding.reason)
	r.queueSize(ctx, finding.location.path, finding.verdict)
}

func (r *baseReport) printSize(ctx context.Context, path string) {
	size, err := exec.CommandContext(ctx, "du", "-sx", "-B1", "--", path).Output()
	amount, _, _ := strings.Cut(string(size), "\t")
	if n, parseErr := strconv.ParseUint(amount, 10, 64); err == nil && parseErr == nil {
		fmt.Fprintf(r.out, "%s allocated in %q\n", humanize.IBytes(n), path)
	} else {
		r.warn(fmt.Sprintf("Size unavailable for %q", path))
	}
}

func (r *baseReport) measureSizes(ctx context.Context) {
	paths := r.sizeQueue
	r.sizeQueue = nil
	if len(paths) == 0 || ctx.Err() != nil {
		return
	}
	// The scan panel and stdout can share a terminal. Finish rendering before
	// streaming size results so both the status and the results stay in scrollback.
	r.stopProgress()
	if output := r.progressTerminal(); output != nil {
		fmt.Fprintf(output, "Measuring sizes (%d eligible)…\n", len(paths))
	}
	for _, path := range paths {
		if ctx.Err() != nil {
			return
		}
		r.printSize(ctx, path)
	}
}

func (r *baseReport) finished(result removalResult) {
	r.log.Info("output base cleanup", "path", result.path, "status", result.status, "reason", result.reason, "quarantine", result.trash)
	if result.status != removed {
		r.warnCleanup(result.path, result.status, result.reason, result.trash)
	}
	r.recordRemoval(bazelBases, result.path, result.status)
}

func (r *baseReport) addInventory(kind itemKind, total int) {
	r.rows[kind] = reportRow{
		total: total, verdicts: map[verdict]int{}, removals: map[removalStatus]int{},
	}
}

func (r *baseReport) gitInspected(item gitFinding) {
	r.log.Info("inspected Git item", "kind", item.kind, "item", item.item, "verdict", item.verdict, "reason", item.reason)
	r.recordInspection(item.kind, item.item, item.verdict, item.reason)
}

func (r *baseReport) gitFinished(item gitOutcome) {
	r.log.Info("Git cleanup", "kind", item.kind, "item", item.item, "status", item.status, "reason", item.reason)
	if item.status != removed || item.reason != "" {
		r.warnCleanup(item.item, item.status, item.reason, "")
	}
	r.recordRemoval(item.kind, item.item, item.status)
}

func (r *baseReport) cacheInspected(ctx context.Context, item repoCacheFinding) {
	r.log.Info("inspected repo cache entry", "path", item.path, "verdict", item.verdict, "reason", item.reason, "last_used", item.lastUsed)
	if item.promoted {
		r.rows[repoCacheEntries].verdicts[keep]--
	}
	r.recordInspection(repoCacheEntries, item.path, item.verdict, item.reason)
	r.queueSize(ctx, item.path, item.verdict)
}

func (r *baseReport) cacheFinished(result repoCacheOutcome) {
	r.log.Info("repo cache cleanup", "path", result.path, "status", result.status, "reason", result.reason, "trash", result.trash)
	if result.busy {
		r.cacheLockSkips++
	} else if result.status != removed {
		r.warnCleanup(result.path, result.status, result.reason, result.trash)
	}
	r.recordRemoval(repoCacheEntries, result.path, result.status)
}

func (r *baseReport) failures() int {
	count := 0
	for _, row := range r.rows {
		count += row.removals[failed] + row.removals[pending]
	}
	return count
}

func (r *baseReport) finish(interrupted bool) {
	r.stopProgress()
	if output, ok := r.out.(*os.File); ok && os.Getenv("TERM") != "dumb" && term.IsTerminal(int(output.Fd())) {
		if width, _, err := term.GetSize(int(output.Fd())); err == nil && width > 1 {
			title := "Workspace cleanup complete"
			if interrupted {
				title = "Workspace cleanup interrupted"
			}
			lipgloss.Fprintln(output, r.progressFrame(title).render(width-1))
			skippedCount, pendingCount, failedCount := 0, 0, 0
			for _, row := range r.rows {
				skippedCount += row.removals[skipped]
				pendingCount += row.removals[pending]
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
	for _, kind := range progressKinds {
		if row, ok := r.rows[kind]; ok {
			fmt.Fprintf(r.out, "%s %d/%d inspected · %d eligible · %d kept · %d review",
				kind, row.scanned(), row.total, row.eligibleRemaining(), row.verdicts[keep], row.verdicts[review])
			if r.prune {
				fmt.Fprintf(r.out, " · %d removed · %d skipped", row.removals[removed], row.removals[skipped])
				if kind == bazelBases || row.removals[pending] != 0 {
					fmt.Fprintf(r.out, " · %d awaiting recovery", row.removals[pending])
				}
				fmt.Fprintf(r.out, " · %d failed", row.removals[failed])
			}
			fmt.Fprintln(r.out)
		}
	}
	r.printDetails()
}

func (r *baseReport) printDetails() {
	if r.rows[gitForeignClones].verdicts[candidate] > 0 && !r.deleteForeignClones {
		fmt.Fprintln(r.out, "Use --prune --delete-foreign-clones to remove eligible independent clones.")
	}
	if r.cacheLockSkips > 0 {
		fmt.Fprintf(r.out, "Bazel's repo cache was busy. Skipped %d entries.\n", r.cacheLockSkips)
	}
	if len(r.skippedScans) > 0 {
		fmt.Fprintf(r.out, "Skipped scans (%d)\n", len(r.skippedScans))
		for _, err := range r.skippedScans {
			fmt.Fprintln(r.out, err)
		}
	}
	for _, warning := range r.warnings {
		fmt.Fprintln(r.out, warning)
	}
	if r.logOpenFailure != "" {
		fmt.Fprintln(r.out, r.logOpenFailure)
	}
	if len(r.cleanupFallback) > 0 {
		fmt.Fprintln(r.out, "Cleanup details (detail log unavailable):")
		for _, detail := range r.cleanupFallback {
			fmt.Fprintln(r.out, detail)
		}
	}
	if r.logPath != "" {
		fmt.Fprintf(r.out, "Details in %s\n", r.logPath)
	}
}
