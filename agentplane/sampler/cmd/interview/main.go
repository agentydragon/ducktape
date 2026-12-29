// Command interview asks one question at a retained sampler request boundary.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	session := flag.String("session-id", "", "source Session UUID")
	owner := flag.String("owner-key", "", "expected Session owner (account UID or service SPIFFE ID)")
	attempt := flag.String("attempt-id", "", "provider attempt intent UUID")
	model := flag.String("model", "", "expected provider model route")
	ingress := flag.String("ingress", "", "expected HTTPS origin of LLM ingress")
	ca := flag.String("ca-file", "", "workload trust bundle")
	cert := flag.String("cert-file", "", "interview workload SVID certificate")
	key := flag.String("key-file", "", "interview workload SVID key")
	databaseFile := flag.String("database-url-file", "", "read-only sampler PostgreSQL URL")
	questionFile := flag.String("question-file", "", "UTF-8 interview question")
	output := flag.String("answer-file", "", "new private file for the answer")
	timeout := flag.Duration("timeout", 0, "total timeout, including request restoration")
	flag.Parse()
	u, err := url.Parse(*ingress)
	if err != nil || u.Scheme != "https" || u.Host == "" || *ingress != "https://"+u.Host ||
		*session == "" || *owner == "" || *attempt == "" || *model == "" || *output == "" ||
		*timeout <= 0 || flag.NArg() != 0 {
		flag.Usage()
		return errors.New("all flags are required; ingress must be an HTTPS origin")
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	question, err := os.ReadFile(*questionFile)
	if err != nil {
		return errors.New("cannot read question")
	}
	client, err := ingressClient(peertls.Config{CAFile: *ca, CertFile: *cert, KeyFile: *key})
	if err != nil {
		return errors.New("invalid interview workload TLS configuration")
	}
	defer client.CloseIdleConnections()
	dsn, err := os.ReadFile(*databaseFile)
	if err != nil || strings.TrimSpace(string(dsn)) == "" {
		return errors.New("cannot read sampler database URL")
	}
	db, err := postgres.Open(ctx, strings.TrimSpace(string(dsn)), 1, 1)
	if err != nil {
		return errors.New("cannot open sampler database")
	}
	defer db.Close()
	source, err := sessionstore.NewReader(db, *timeout).LoadProviderRequest(ctx, *session, *owner, *attempt)
	if err != nil {
		return errors.New("cannot restore the selected attempt for this Session and owner")
	}
	job := interview{baseURL: *ingress, model: *model, question: string(question)}
	file, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("cannot create new answer file")
	}
	text, err := job.ask(ctx, client, source)
	if err != nil {
		file.Close()
		os.Remove(*output)
		return err
	}
	_, writeErr := file.WriteString(text)
	if err := file.Close(); err != nil || writeErr != nil {
		os.Remove(*output)
		return errors.New("cannot write answer")
	}
	return nil
}

func ingressClient(credentials peertls.Config) (*http.Client, error) {
	tls, err := credentials.ClientTLSConfig(peertls.LLMIngressURI)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Transport:     &http.Transport{TLSClientConfig: tls},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("unexpected provider redirect") },
	}, nil
}
