// Command ops renders a manual staging Job and publishes health to one apply Pod.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"regexp"
	"syscall"
	"text/template"

	"github.com/google/uuid"
)

//go:embed job.yaml.tmpl
var jobYAML string

type job struct {
	Service, Image, Session string
	Sampler, All, Apply     bool
	Deadline, Rate          int64
}

func render(out io.Writer, args []string) error {
	var j job
	flags := flag.NewFlagSet("render", flag.ContinueOnError)
	flags.StringVar(&j.Service, "service", "", "central-sampler or history-service")
	flags.StringVar(&j.Image, "image", "", "deployed service image with a devel tag or sha256 digest")
	flags.StringVar(&j.Session, "session", "", "one Session UUID")
	flags.BoolVar(&j.All, "all", false, "scan every Session")
	flags.BoolVar(&j.Apply, "apply", false, "require live measurements and prune, default is dry-run")
	flags.Int64Var(&j.Deadline, "deadline-seconds", 3600, "Job deadline including pauses")
	flags.Int64Var(&j.Rate, "bytes-per-second", 1<<20, "source bytes per second")
	if err := flags.Parse(args); err != nil {
		return err
	}
	j.Sampler = j.Service == "central-sampler"
	if flags.NArg() != 0 || (!j.Sampler && j.Service != "history-service") || j.Deadline <= 0 || j.Rate <= 0 {
		return errors.New("provide a supported service and positive deadline and rate")
	}
	repo := "git.allegedly.works/ducktape-ci/agentplane-" + j.Service
	if !regexp.MustCompile("^" + regexp.QuoteMeta(repo) + "(:devel-[0-9]{14}-[a-f0-9]{7,40}|@sha256:[a-f0-9]{64})$").MatchString(j.Image) {
		return errors.New("expected deployed image for " + j.Service)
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
	return template.Must(template.New("job").Parse(jobYAML)).Execute(out, j)
}

func run(ctx context.Context, args []string) error {
	if len(args) != 0 {
		switch args[0] {
		case "render":
			return render(os.Stdout, args[1:])
		case "sample", "publish":
			return monitor(ctx, args[0], args[1:])
		}
	}
	return errors.New("use render -h to prepare a Job, sample -h to inspect health or publish -h to feed the guard")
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
