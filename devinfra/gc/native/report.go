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

	"github.com/dustin/go-humanize"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

type filesystemUsage struct {
	path   string
	before uint64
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
	lineWidth   int
	warnings    []string
}

func newReport(out, progress io.Writer, prune, showAll, sizes bool, locations []baseLocation) *baseReport {
	report := &baseReport{
		out: out, progressOut: progress, prune: prune, showAll: showAll, sizes: sizes,
		total: len(locations), verdicts: map[verdict]int{}, removals: map[removalStatus]int{},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)), terminalFD: -1,
	}
	if file, ok := progress.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		report.terminalFD = int(file.Fd())
	}
	if prune {
		report.filesystems = measureFilesystems(locations)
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
	file, err := os.CreateTemp(dir, "bazel-bases-*.log")
	if err != nil {
		return nil, err
	}
	r.logPath = file.Name()
	r.log = slog.New(slog.NewTextHandler(file, nil))
	return file, nil
}

func measureFilesystems(locations []baseLocation) []filesystemUsage {
	var filesystems []filesystemUsage
	seen := map[uint64]bool{}
	seenParents := map[string]bool{}
	for _, location := range locations {
		parent := filepath.Dir(location.path)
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
			filesystems = append(filesystems, filesystemUsage{path: parent, before: available})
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

func (r *baseReport) progress(stopping bool) {
	if r.terminalFD < 0 {
		return
	}
	line := r.summary()
	if r.prune {
		line += fmt.Sprintf(" · %d removed · %s", r.removals[removed], r.spaceChanges())
	}
	if stopping {
		line = "Stopping · " + line
	}
	width, _, err := term.GetSize(r.terminalFD)
	r.clearLine()
	if err == nil && width > 0 {
		// The counters are the priority. Avoid wrapping the line on a
		// narrow terminal while leaving the full summary for the end.
		lineRunes := []rune(line)
		line = string(lineRunes[:min(len(lineRunes), width-1)])
	}
	fmt.Fprint(r.progressOut, line)
	r.lineWidth = len([]rune(line))
}

func (r *baseReport) clearLine() {
	if r.lineWidth != 0 {
		fmt.Fprintf(r.progressOut, "\r%s\r", strings.Repeat(" ", r.lineWidth))
		r.lineWidth = 0
	}
}

func (r *baseReport) finish(interrupted bool) {
	r.clearLine()
	if interrupted {
		fmt.Fprintln(r.out, "Interrupted.")
	}
	fmt.Fprintln(r.out, r.summary())
	if r.prune {
		fmt.Fprintf(r.out, "%s · %s\n", r.cleanupSummary(), r.spaceChanges())
	}
	for _, warning := range r.warnings {
		fmt.Fprintln(r.out, warning)
	}
	if r.logPath != "" {
		fmt.Fprintf(r.out, "Details in %s\n", r.logPath)
	}
}
