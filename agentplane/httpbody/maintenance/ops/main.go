// Command ops renders a manual staging Job and publishes health to one apply Pod.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"io"
	"log/slog"
	"math"
	"os"
	"os/signal"
	"regexp"
	"syscall"
	"text/template"
	"time"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/httpbody/maintenance"
	"github.com/agentydragon/ducktape/agentplane/journalmaintenance"
	"github.com/google/uuid"
)

//go:embed job.yaml.tmpl
var jobYAML string

type phase struct {
	Name, Service, Image, Session string
	LegacyWriter                  string
	Sampler, All, Apply, Bulk     bool
	Journal, HistoryRead          bool
	JournalScope                  journalmaintenance.Scope
	RecentTail                    uint64
	Rate, ArchiveFloor            int64
}

func (p phase) validateImage() error {
	repo := "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-" + p.Service
	if !regexp.MustCompile("^" + regexp.QuoteMeta(repo) + "(:devel-[0-9]{14}-[a-f0-9]{7,40}|@sha256:[a-f0-9]{64})$").MatchString(p.Image) {
		return errors.New("expected deployed image for " + p.Service)
	}
	return nil
}

type job struct {
	Deadline   int64
	DiskMaxAge time.Duration
	// With two phases the first runs to completion as an init container.
	First *phase
	Main  phase
}

func (j job) write(out io.Writer) error {
	return template.Must(template.New("job").Parse(jobYAML)).Execute(out, j)
}

func renderBulk(out io.Writer, args []string) error {
	flags := flag.NewFlagSet("render-bulk", flag.ContinueOnError)
	sampler := flags.String("sampler-image", "", "include Sampler using this deployed image")
	history := flags.String("history-image", "", "include History using this deployed image")
	var legacyWriter, legacySession string
	flags.Func("legacy-sampler-writer", "restrict cleanup to the historical ServiceAccount namespace/name/uid", func(value string) error {
		if _, err := maintenance.ParseLegacySamplerWriter(value); err != nil {
			return err
		}
		legacyWriter = value
		return nil
	})
	flags.Func("legacy-sampler-session", "one Sampler Session UUID for the historical ServiceAccount comparison", func(value string) error {
		if !canonicaluuid.Valid(value) {
			return errors.New("expected a canonical nonzero Session UUID")
		}
		legacySession = value
		return nil
	})
	apply := flags.Bool("apply", false, "prune eligible bodies, default is dry-run")
	deadline := flags.Int64("deadline-seconds", 48*60*60, "total Job deadline including pauses")
	rate := flags.Int64("bytes-per-second", 1<<20, "source bytes per second")
	diskMaxAge := maintenance.DiskMaxAgeFlag(flags)
	reserve := flags.Int64("backup-reserve-gib", 80, "headroom for backups and live traffic above the 8 GiB archive floor")
	if err := flags.Parse(args); err != nil {
		return err
	}
	// An empty image lookup must not silently turn a two-phase run into a
	// History-only cleanup.
	var emptyImage bool
	flags.Visit(func(f *flag.Flag) {
		if (f.Name == "sampler-image" || f.Name == "history-image") && f.Value.String() == "" {
			emptyImage = true
		}
	})
	if *diskMaxAge <= 0 {
		return errors.New("--disk-max-age must be positive")
	}
	if flags.NArg() != 0 || emptyImage || (*sampler == "" && *history == "") || *deadline <= 0 || *rate <= 0 ||
		*reserve <= 0 || *reserve > (math.MaxInt64>>30)-8 {
		return errors.New("provide deployed image(s) and positive deadline, rate and backup reserve")
	}
	if (legacySession != "") != (legacyWriter != "" && *sampler != "") {
		return errors.New("--legacy-sampler-session is required exactly when combining --legacy-sampler-writer and --sampler-image")
	}
	j := job{Deadline: *deadline, DiskMaxAge: *diskMaxAge}
	for _, p := range []phase{
		{Name: "sampler", Service: "central-sampler", Image: *sampler, Sampler: true},
		{Name: "history", Service: "history-service", Image: *history},
	} {
		if p.Image == "" {
			continue
		}
		if err := p.validateImage(); err != nil {
			return err
		}
		p.LegacyWriter = legacyWriter
		if p.Sampler {
			p.Session = legacySession
		}
		p.All, p.Bulk, p.Apply = p.Session == "", true, *apply
		p.Rate, p.ArchiveFloor = *rate, (*reserve+8)<<30
		if j.Main.Image != "" {
			first := j.Main
			j.First = &first
		}
		j.Main = p
	}
	return j.write(out)
}

func renderJournal(out io.Writer, args []string) error {
	flags := flag.NewFlagSet("render-journal", flag.ContinueOnError)
	sampler := flags.String("sampler-image", "", "include Sampler using this deployed image")
	var scope journalmaintenance.Scope
	scope.Flags(flags)
	apply := flags.Bool("apply", false, "reclaim selected journal ranges, default is dry-run")
	dryRun := flags.Bool("dry-run", false, "explicitly render a non-mutating preview")
	deadline := flags.Int64("deadline-seconds", 48*60*60, "total Job deadline including pauses")
	rate := flags.Int64("bytes-per-second", 1<<20, "source bytes per second")
	diskMaxAge := maintenance.DiskMaxAgeFlag(flags)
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
	p := phase{
		Name:         "sampler",
		Service:      "central-sampler",
		Image:        *sampler,
		Sampler:      true,
		Bulk:         true,
		Journal:      true,
		HistoryRead:  !*apply,
		JournalScope: scope,
		RecentTail:   *recentTail,
		Apply:        *apply,
		Rate:         *rate,
		ArchiveFloor: (*reserve + 8) << 30,
	}
	if err := p.validateImage(); err != nil {
		return err
	}
	return (job{Deadline: *deadline, DiskMaxAge: *diskMaxAge, Main: p}).write(out)
}

func render(out io.Writer, args []string) error {
	j := phase{Name: "prune"}
	var deadline int64
	flags := flag.NewFlagSet("render", flag.ContinueOnError)
	flags.StringVar(&j.Service, "service", "", "central-sampler or history-service")
	flags.StringVar(&j.Image, "image", "", "deployed service image with a devel tag or sha256 digest")
	flags.StringVar(&j.Session, "session", "", "one Session UUID")
	flags.BoolVar(&j.All, "all", false, "scan every Session")
	flags.BoolVar(&j.Apply, "apply", false, "require live measurements and prune, default is dry-run")
	flags.Int64Var(&deadline, "deadline-seconds", 3600, "Job deadline including pauses")
	flags.Int64Var(&j.Rate, "bytes-per-second", 1<<20, "source bytes per second")
	if err := flags.Parse(args); err != nil {
		return err
	}
	j.Sampler = j.Service == "central-sampler"
	if flags.NArg() != 0 || (!j.Sampler && j.Service != "history-service") || deadline <= 0 || j.Rate <= 0 {
		return errors.New("provide a supported service and positive deadline and rate")
	}
	if err := j.validateImage(); err != nil {
		return err
	}
	if j.All == (j.Session != "") {
		return errors.New("select exactly one of --session ID or --all")
	}
	if !j.All {
		id, err := uuid.Parse(j.Session)
		if err != nil || id == uuid.Nil {
			return errors.New("expected a nonzero Session UUID")
		}
		j.Session = id.String()
	}
	return (job{Deadline: deadline, Main: j}).write(out)
}

func run(ctx context.Context, args []string) error {
	if len(args) != 0 {
		switch args[0] {
		case "render-bulk":
			return renderBulk(os.Stdout, args[1:])
		case "render-journal":
			return renderJournal(os.Stdout, args[1:])
		case "render":
			return render(os.Stdout, args[1:])
		case "sample", "publish":
			return monitor(ctx, args[0], args[1:])
		}
	}
	return errors.New("use render-bulk -h, render-journal -h or render -h to prepare a Job, sample -h to inspect health or publish -h to feed the guard")
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, flag.ErrHelp) {
		slog.Error("HTTP body maintenance", "error", err)
		os.Exit(1)
	}
}
