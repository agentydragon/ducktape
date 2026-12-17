// Command ops renders a guarded Sampler journal Job for manual review.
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

	"github.com/agentydragon/ducktape/agentplane/journalmaintenance"
)

//go:embed job.yaml.tmpl
var jobYAML string

type job struct {
	Image                        string
	Apply                        bool
	JournalScope                 journalmaintenance.Scope
	RecentTail                   uint64
	Rate, ArchiveFloor, Deadline int64
	DiskMaxAge                   time.Duration
}

var deployedImage = regexp.MustCompile(`^registry-gitlab\.allegedly\.works/agentydragon/ducktape/agentplane-central-sampler(:devel-[0-9]{14}-[a-f0-9]{7,40}|@sha256:[a-f0-9]{64})$`)

func renderJournal(out io.Writer, args []string) error {
	flags := flag.NewFlagSet("render-journal", flag.ContinueOnError)
	sampler := flags.String("sampler-image", "", "include Sampler using this deployed image")
	var scope journalmaintenance.Scope
	scope.Flags(flags)
	apply := flags.Bool("apply", false, "reclaim selected journal ranges, default is dry-run")
	dryRun := flags.Bool("dry-run", false, "explicitly render a non-mutating preview")
	deadline := flags.Int64("deadline-seconds", 48*60*60, "total Job deadline including pauses")
	rate := flags.Int64("bytes-per-second", 1<<20, "source bytes per second")
	diskMaxAge := journalmaintenance.DiskMaxAgeFlag(flags)
	reserve := flags.Int64("backup-reserve-gib", 80, "headroom for backups and live traffic above the 8 GiB archive floor")
	recentTail := flags.Uint64("recent-tail", journalmaintenance.MinRecentTail, "recent journal entries to keep out of reclamation")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *sampler == "" || (*apply && *dryRun) || *deadline <= 0 || *rate <= 0 ||
		*diskMaxAge <= 0 || *reserve <= 0 || *reserve > (math.MaxInt64>>30)-8 {
		return errors.New("provide a deployed Sampler image and positive deadline, rate, disk age and backup reserve")
	}
	if err := scope.Validate(*apply, *recentTail); err != nil {
		return err
	}
	if !deployedImage.MatchString(*sampler) {
		return errors.New("expected deployed image for central-sampler")
	}
	j := job{
		Image:        *sampler,
		JournalScope: scope,
		RecentTail:   *recentTail,
		Apply:        *apply,
		Rate:         *rate,
		ArchiveFloor: (*reserve + 8) << 30,
		Deadline:     *deadline,
		DiskMaxAge:   *diskMaxAge,
	}
	return template.Must(template.New("job").Parse(jobYAML)).Execute(out, j)
}

func main() {
	if len(os.Args) < 2 || os.Args[1] != "render-journal" {
		slog.Error("use render-journal -h to prepare a Sampler journal Job")
		os.Exit(1)
	}
	if err := renderJournal(os.Stdout, os.Args[2:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		slog.Error("render journal maintenance Job", "error", err)
		os.Exit(1)
	}
}
