// Command ops renders a guarded Sampler journal or Code Mode frame Job for manual review.
package main

import (
	_ "embed"
	"errors"
	"flag"
	"io"
	"log/slog"
	"math"
	"os"
	"regexp"
	"text/template"
	"time"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/journalmaintenance"
)

//go:embed job.yaml.tmpl
var jobYAML string

type job struct {
	// Image is the Sampler's: the monitor runs it, and so does the worker unless HistoryImage is set.
	Image string
	// CodeModeFrames selects prune-code-mode-frames over bulk-reclaim-journal.
	CodeModeFrames               bool
	HistoryImage                 string
	Apply                        bool
	JournalScope                 journalmaintenance.Scope
	RecentTail                   uint64
	Rate, ArchiveFloor, Deadline int64
	DiskMaxAge                   time.Duration
}

// Reclaims reports whether the worker needs the Sampler's workload identity to reach History.
func (j job) Reclaims() bool { return j.Apply && !j.CodeModeFrames }

var (
	deployedImage        = regexp.MustCompile(`^registry-gitlab\.allegedly\.works/agentydragon/ducktape/agentplane-central-sampler(:devel-[0-9]{14}-[a-f0-9]{7,40}|@sha256:[a-f0-9]{64})$`)
	deployedHistoryImage = regexp.MustCompile(`^registry-gitlab\.allegedly\.works/agentydragon/ducktape/agentplane-history-service(:devel-[0-9]{14}-[a-f0-9]{7,40}|@sha256:[a-f0-9]{64})$`)
)

// guardFlags are the pacing and safety limits every rendered Job takes.
type guardFlags struct {
	deadline, rate, reserve *int64
	diskMaxAge              *time.Duration
}

func addGuardFlags(flags *flag.FlagSet) guardFlags {
	return guardFlags{
		deadline:   flags.Int64("deadline-seconds", 48*60*60, "total Job deadline including pauses"),
		rate:       flags.Int64("bytes-per-second", 1<<20, "source bytes per second"),
		diskMaxAge: journalmaintenance.DiskMaxAgeFlag(flags),
		reserve:    flags.Int64("backup-reserve-gib", 80, "headroom for backups and live traffic above the 8 GiB archive floor"),
	}
}

func (g guardFlags) job() (job, error) {
	if *g.deadline <= 0 || *g.rate <= 0 || *g.diskMaxAge <= 0 || *g.reserve <= 0 || *g.reserve > (math.MaxInt64>>30)-8 {
		return job{}, errors.New("provide a positive deadline, rate, disk age and backup reserve")
	}
	return job{Rate: *g.rate, ArchiveFloor: (*g.reserve + 8) << 30, Deadline: *g.deadline, DiskMaxAge: *g.diskMaxAge}, nil
}

func renderJournal(out io.Writer, args []string) error {
	flags := flag.NewFlagSet("render-journal", flag.ContinueOnError)
	sampler := flags.String("sampler-image", "", "include Sampler using this deployed image")
	var scope journalmaintenance.Scope
	scope.Flags(flags)
	apply := flags.Bool("apply", false, "reclaim selected journal ranges, default is dry-run")
	dryRun := flags.Bool("dry-run", false, "explicitly render a non-mutating preview")
	guard := addGuardFlags(flags)
	recentTail := flags.Uint64("recent-tail", journalmaintenance.MinRecentTail, "recent journal entries to keep out of reclamation")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *sampler == "" || (*apply && *dryRun) {
		return errors.New("provide a deployed Sampler image and at most one of --apply and --dry-run")
	}
	j, err := guard.job()
	if err != nil {
		return err
	}
	if err := scope.Validate(*apply, *recentTail); err != nil {
		return err
	}
	if !deployedImage.MatchString(*sampler) {
		return errors.New("expected deployed image for central-sampler")
	}
	j.Image, j.JournalScope, j.RecentTail, j.Apply = *sampler, scope, *recentTail, *apply
	return template.Must(template.New("job").Parse(jobYAML)).Execute(out, j)
}

func renderCodeModeFrames(out io.Writer, args []string) error {
	flags := flag.NewFlagSet("render-code-mode-frames", flag.ContinueOnError)
	sampler := flags.String("sampler-image", "", "deployed Sampler image, for the monitor and the Sampler pass")
	history := flags.String("history-image", "", "run the History pass with this deployed image instead of the Sampler pass")
	session := flags.String("session", "", "scan one Session UUID")
	all := flags.Bool("all", false, "scan every Session")
	apply := flags.Bool("apply", false, "empty the payloads of Code Mode host frames")
	dryRun := flags.Bool("dry-run", false, "count the frames without writing")
	guard := addGuardFlags(flags)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *apply == *dryRun || *all == (*session != "") || (*session != "" && !canonicaluuid.Valid(*session)) {
		return errors.New("select exactly one of --session UUID / --all and --dry-run / --apply")
	}
	j, err := guard.job()
	if err != nil {
		return err
	}
	if !deployedImage.MatchString(*sampler) || (*history != "" && !deployedHistoryImage.MatchString(*history)) {
		return errors.New("expected deployed images for central-sampler and, for the History pass, history-service")
	}
	j.CodeModeFrames, j.Image, j.HistoryImage, j.Apply = true, *sampler, *history, *apply
	if *session != "" {
		j.JournalScope.Sessions = []string{*session}
	}
	return template.Must(template.New("job").Parse(jobYAML)).Execute(out, j)
}

func main() {
	render := map[string]func(io.Writer, []string) error{
		"render-journal": renderJournal, "render-code-mode-frames": renderCodeModeFrames,
	}
	if len(os.Args) < 2 || render[os.Args[1]] == nil {
		slog.Error("use render-journal -h or render-code-mode-frames -h to prepare a guarded Job")
		os.Exit(1)
	}
	if err := render[os.Args[1]](os.Stdout, os.Args[2:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		slog.Error("render journal maintenance Job", "error", err)
		os.Exit(1)
	}
}
