package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/httpbody/maintenance"
)

type kubectl func(ctx context.Context, stdin []byte, args ...string) ([]byte, error)

func operator(contextName string) kubectl {
	return func(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "kubectl", append([]string{"--context", contextName, "-n", "agentplane-staging"}, args...)...)
		cmd.Stdin = bytes.NewReader(stdin)
		cmd.Stderr = os.Stderr
		return cmd.Output()
	}
}

type publisher struct {
	kube                     kubectl
	pod, primary, postmaster string
}

const (
	mimir = "/api/v1/namespaces/monitoring/services/http:mimir-gateway:http-metrics/proxy/prometheus/api/v1/query?query="
	// Keep the destination unchanged until the full sample is ready. A dropped
	// stdin can produce a truncated file, which the guard also rejects.
	install = `set -eu
tmp=$(mktemp /control/health.XXXXXX)
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
mv -f "$tmp" /control/health.json`
)

func (p *publisher) sample(ctx context.Context) ([]byte, error) {
	started := time.Now().UTC()
	raw, err := p.kube(ctx, nil, "get", "--raw", mimir+url.QueryEscape(maintenance.DiskQuery()))
	if err != nil {
		return nil, fmt.Errorf("read Mimir: %w", err)
	}
	c, err := maintenance.DiskCapacity(raw, started, time.Now())
	if err != nil {
		return nil, err
	}
	// Disks are scraped once a minute. Accept at most one interval of lag
	// at the start of a round. The Job expires the entire round after 30s,
	// bounding disk age at 90s even if the publisher disappears.
	slog.InfoContext(ctx, "oldest disk scrape", "observed_at", c.Observed)
	if started.Sub(c.Observed) > time.Minute {
		return []byte(`{"pause":true}`), nil
	}
	// Use a single connection to pin the server identity and read replication
	// state. A demoted or restarted primary requires an operator to recheck it.
	query := append([]byte("SELECT CASE WHEN pg_is_in_recovery() THEN 'standby' ELSE pg_postmaster_start_time()::text END;\n"), maintenance.HealthSQL...)
	rows, err := p.kube(ctx, query, "exec", "-i", p.primary, "-c", "postgres", "--",
		"env", "PGOPTIONS=-c default_transaction_read_only=on -c statement_timeout=5000",
		"psql", "-XAtq", "-d", "postgres", "-v", "ON_ERROR_STOP=1",
		"-v", "observed_at="+started.Format(time.RFC3339Nano),
		"-v", "free_bytes="+strconv.FormatInt(c.Free, 10),
		"-v", "archive_free_bytes="+strconv.FormatInt(c.ArchiveFree, 10))
	if err != nil {
		return nil, fmt.Errorf("read replication and archiving: %w", err)
	}
	instance, rawSample, found := bytes.Cut(rows, []byte("\n"))
	if !found || len(instance) == 0 || string(instance) == "standby" ||
		(p.postmaster != "" && p.postmaster != string(instance)) {
		return nil, errors.New("check primary identity before resuming")
	}
	p.postmaster = string(instance)
	if len(rawSample) == 0 || rawSample[0] != '{' || !json.Valid(rawSample) {
		return nil, errors.New("invalid PostgreSQL health result")
	}
	return rawSample, nil
}

func (p *publisher) control(ctx context.Context, input []byte, command ...string) error {
	_, err := p.kube(ctx, input, append([]string{"exec", "-i", p.pod, "-c", "control", "--"}, command...)...)
	return err
}

func (p *publisher) watch(ctx context.Context) (err error) {
	var uid string
	defer func() {
		if err != nil && uid != "" {
			// Revoke promptly on interruption or a failed refresh. If the API is
			// unreachable the consumer's independent freshness check still applies.
			if removeErr := p.control(context.Background(), nil, "rm", "-f", "/control/health.json"); removeErr != nil {
				slog.Warn("could not revoke sample, check Pod completion or wait for expiry", "error", removeErr)
			}
		}
	}()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		state, err := p.kube(ctx, nil, "get", "pod", p.pod, "-o",
			`jsonpath={.metadata.uid}{" "}{.metadata.ownerReferences[?(@.controller==true)].name}{" "}{.status.phase}`)
		if err != nil {
			return err
		}
		fields := strings.Fields(string(state))
		if len(fields) != 3 || fields[1] != "http-body-prune" || (uid != "" && fields[0] != uid) {
			uid = "" // Never send a control command to a replacement Pod.
			return errors.New("check maintenance Pod identity")
		}
		uid = fields[0]
		switch fields[2] {
		case "Succeeded":
			return nil
		case "Running":
		default:
			return fmt.Errorf("check maintenance Pod %s, phase %q", p.pod, fields[2])
		}
		data, err := p.sample(ctx)
		if err != nil {
			return err
		}
		if err := p.control(ctx, data, "sh", "-c", install); err != nil {
			return fmt.Errorf("install sample: %w", err)
		}
		slog.InfoContext(ctx, "published guard", "pod", p.pod, "sample", json.RawMessage(data))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func monitor(ctx context.Context, command string, args []string) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	contextName := flags.String("context", "", "staging kubectl context")
	p := publisher{}
	if command == "publish" {
		flags.StringVar(&p.pod, "pod", "", "running http-body-prune Pod name")
	}
	flags.StringVar(&p.primary, "primary", "", "current postgres primary Pod name")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *contextName == "" || (p.primary != "postgres-1" && p.primary != "postgres-3") {
		return errors.New("provide --context and --primary postgres-N")
	}
	p.kube = operator(*contextName)
	if command == "sample" {
		data, err := p.sample(ctx)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(os.Stdout, string(bytes.TrimSpace(data)))
		return err
	}
	if !regexp.MustCompile("^http-body-prune-[a-z0-9]{5}$").MatchString(p.pod) {
		return errors.New("provide --pod http-body-prune-xxxxx")
	}
	return p.watch(ctx)
}
