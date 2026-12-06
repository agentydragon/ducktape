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

type reportRow struct {
	total    int
	verdicts map[verdict]int
	removals map[removalStatus]int
}

func (r reportRow) scanned() int {
	return r.verdicts[candidate] + r.verdicts[keep] + r.verdicts[review]
}

type baseReport struct {
	out                 io.Writer
	progressOut         io.Writer
	log                 *slog.Logger
	logPath             string
	filesystems         []filesystemUsage
	showAll             bool
	sizes               bool
	prune               bool
	live                *terminalProgress
	rows                map[itemKind]reportRow
	checkingPRs         int
	cacheActivity       string
	cacheLockSkips      int
	activeRemovals      int
	deleteForeignClones bool
	warnings            []string
	logOpenFailure      string
	cleanupFallback     []string
}

func newReport(out, progress io.Writer, prune, showAll, sizes bool, locations []baseLocation) *baseReport {
	report := &baseReport{
		out: out, progressOut: progress, prune: prune, showAll: showAll, sizes: sizes,
		log: slog.New(slog.NewTextHandler(io.Discard, nil)), rows: map[itemKind]reportRow{},
	}
	report.addInventory(bazelBases, len(locations), nil)
	if prune {
		paths := make([]string, 0, len(locations))
		for _, location := range locations {
			paths = append(paths, location.path)
		}
		report.filesystems = measureFilesystems(paths)
	}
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

func (r *baseReport) logUnavailable(err error) {
	message := "Cannot open detail log: " + err.Error()
	r.logOpenFailure = message
	r.warn(message)
}

// Keep overflowed cleanup outcomes visible when their detail log could not be created.
func (r *baseReport) warnCleanup(message string) {
	if r.logOpenFailure != "" && len(r.warnings) >= 3 {
		r.cleanupFallback = append(r.cleanupFallback, message)
	}
	r.warn(message)
}

func (r *baseReport) inspected(ctx context.Context, finding baseFinding) {
	r.rows[bazelBases].verdicts[finding.verdict]++
	r.log.Info("inspected output base", "path", finding.location.path, "workspace", finding.workspace,
		"verdict", finding.verdict, "reason", finding.reason)
	if finding.verdict == review {
		r.warn(fmt.Sprintf("Review %q: %s", finding.location.path, finding.reason))
	}
	if r.showAll {
		fmt.Fprintf(r.out, "%s %q: %s\n", finding.verdict, finding.location.path, finding.reason)
	}
	if r.sizes && finding.verdict == candidate {
		r.printSize(ctx, finding.location.path)
	}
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

func (r *baseReport) finished(result removalResult) {
	r.rows[bazelBases].removals[result.status]++
	r.log.Info("output base cleanup", "path", result.path, "status", result.status, "reason", result.reason, "quarantine", result.trash)
	if result.status != removed {
		message := fmt.Sprintf("%s %q: %s", result.status, result.path, result.reason)
		if result.trash != "" {
			message += fmt.Sprintf(" (%q)", result.trash)
		}
		r.warnCleanup(message)
	}
	if r.showAll {
		fmt.Fprintf(r.out, "%s %q\n", result.status, result.path)
	}
}

func (r *baseReport) summary() string {
	row := r.rows[bazelBases]
	return fmt.Sprintf("Bazel bases %d/%d inspected · %d eligible · %d kept · %d review",
		row.scanned(), row.total, row.verdicts[candidate], row.verdicts[keep], row.verdicts[review])
}

func (r *baseReport) cleanupSummary() string {
	row := r.rows[bazelBases]
	return fmt.Sprintf("%d removed · %d skipped · %d awaiting recovery · %d failed",
		row.removals[removed], row.removals[skipped], row.removals[pending], row.removals[failed])
}

func (r *baseReport) addGitInventory(inventory gitInventory) {
	r.addInventory(inventory.kind, inventory.total, inventory.filesystems)
}

func (r *baseReport) addInventory(kind itemKind, total int, filesystems []filesystemUsage) {
	r.addFilesystems(filesystems)
	r.rows[kind] = reportRow{
		total: total, verdicts: map[verdict]int{}, removals: map[removalStatus]int{},
	}
}

func (r *baseReport) addFilesystems(filesystems []filesystemUsage) {
	seen := map[uint64]bool{}
	for _, fs := range r.filesystems {
		seen[fs.device] = true
	}
	for _, fs := range filesystems {
		if !seen[fs.device] {
			r.filesystems = append(r.filesystems, fs)
		}
	}
}

func (r *baseReport) gitInspected(item gitFinding) {
	r.rows[item.kind].verdicts[item.verdict]++
	r.log.Info("inspected Git item", "kind", item.kind, "item", item.item, "verdict", item.verdict, "reason", item.reason)
	if item.verdict == review {
		r.warn(fmt.Sprintf("Review %s %q: %s", strings.ToLower(string(item.kind)), item.item, item.reason))
	}
	if r.showAll {
		fmt.Fprintf(r.out, "%s %s %q: %s\n", item.kind, item.verdict, item.item, item.reason)
	}
}

func (r *baseReport) gitFinished(item gitOutcome) {
	r.rows[item.kind].removals[item.status]++
	r.log.Info("Git cleanup", "kind", item.kind, "item", item.item, "status", item.status, "reason", item.reason)
	if item.status != removed || item.reason != "" {
		r.warnCleanup(fmt.Sprintf("%s %q: %s", item.status, item.item, item.reason))
	}
	if r.showAll {
		fmt.Fprintf(r.out, "%s %s %q\n", item.kind, item.status, item.item)
	}
}

func (r *baseReport) cacheInspected(ctx context.Context, item repoCacheFinding) {
	row := r.rows[repoCacheEntries]
	if item.promoted {
		row.verdicts[keep]--
	}
	row.verdicts[item.verdict]++
	r.log.Info("inspected repo cache entry", "path", item.path, "verdict", item.verdict, "reason", item.reason, "last_used", item.lastUsed)
	if item.verdict == review {
		r.warn(fmt.Sprintf("Review repo cache entry %q: %s", item.path, item.reason))
	}
	if r.showAll {
		fmt.Fprintf(r.out, "Repo cache %s %q: %s\n", item.verdict, item.path, item.reason)
	}
	if r.sizes && item.verdict == candidate {
		r.printSize(ctx, item.path)
	}
}

func (r *baseReport) cacheFinished(result repoCacheOutcome) {
	r.rows[repoCacheEntries].removals[result.status]++
	r.log.Info("repo cache cleanup", "path", result.path, "status", result.status, "reason", result.reason, "trash", result.trash)
	if result.busy {
		r.cacheLockSkips++
	} else if result.status != removed {
		message := fmt.Sprintf("%s %q: %s", result.status, result.path, result.reason)
		if result.trash != "" {
			message += fmt.Sprintf(" (%q)", result.trash)
		}
		r.warnCleanup(message)
	}
	if r.showAll {
		fmt.Fprintf(r.out, "Repo cache %s %q\n", result.status, result.path)
	}
}

func (r *baseReport) failures() int {
	count := 0
	for _, row := range r.rows {
		count += row.removals[failed] + row.removals[pending]
	}
	return count
}

func (r *baseReport) tracksSpace() bool {
	_, worktrees := r.rows[gitWorktrees]
	_, cache := r.rows[repoCacheEntries]
	_, clones := r.rows[gitForeignClones]
	_, bases := r.rows[bazelBases]
	return bases || worktrees || cache || clones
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
	if _, ok := r.rows[bazelBases]; ok {
		fmt.Fprintln(r.out, r.summary())
		if r.prune {
			fmt.Fprintln(r.out, r.cleanupSummary())
		}
	}
	for _, kind := range []itemKind{gitWorktrees, gitBranches, gitForeignClones, repoCacheEntries} {
		if row, ok := r.rows[kind]; ok {
			fmt.Fprintf(r.out, "%s %d/%d inspected · %d eligible · %d kept · %d review",
				kind, row.scanned(), row.total, row.verdicts[candidate], row.verdicts[keep], row.verdicts[review])
			if r.prune {
				fmt.Fprintf(r.out, " · %d removed · %d skipped", row.removals[removed], row.removals[skipped])
				if row.removals[pending] != 0 {
					fmt.Fprintf(r.out, " · %d awaiting recovery", row.removals[pending])
				}
				fmt.Fprintf(r.out, " · %d failed", row.removals[failed])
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
	if r.rows[gitForeignClones].verdicts[candidate] > 0 && !r.deleteForeignClones {
		fmt.Fprintln(r.out, "Use --prune --delete-foreign-clones to remove eligible independent clones.")
	}
	if r.cacheLockSkips > 0 {
		fmt.Fprintf(r.out, "Bazel's repo cache was busy. Skipped %d entries.\n", r.cacheLockSkips)
	}
	logFailureShown := false
	for _, warning := range r.warnings {
		fmt.Fprintln(r.out, warning)
		if warning == r.logOpenFailure {
			logFailureShown = true
		}
	}
	if r.logOpenFailure != "" && !logFailureShown {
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
