package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/diagnostics"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	transport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
)

func TestPassthroughPreservesDestinationTLSWithoutPolicyOrCallerHeaders(t *testing.T) {
	lab := newLab(t)
	lab.allow() // The destination, rather than an interception rule, owns admission.
	ca := transporttesting.NewCA(t)
	serverCredentials := ca.Issue(t, transport.HistoryIngressURI)
	serverTLS, err := serverCredentials.WorkloadServerTLSConfig(transport.HistoryIngressURI)
	if err != nil {
		t.Fatal(err)
	}
	runtimeURI := "spiffe://agentplane/test/environment-uid/credential"
	service := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 || r.TLS.PeerCertificates[0].URIs[0].String() != runtimeURI {
			t.Error("destination did not receive the Runtime's certificate")
		}
		if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("X-Agentplane-Subject") != "" {
			t.Error("proxy asserted a caller to the destination")
		}
		_, _ = io.WriteString(w, "service-authenticated")
	}))
	// httptest injects its localhost certificate when Certificates is empty,
	// even with the shared transport's rotating GetCertificate callback.
	pair, err := tls.LoadX509KeyPair(serverCredentials.CertFile, serverCredentials.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	serverTLS.Certificates = []tls.Certificate{pair}
	service.TLS = serverTLS
	service.StartTLS()
	defer service.Close()
	_, port, err := net.SplitHostPort(service.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	authority := fixtureHost + ":" + port
	lab.proxy.options.TLSPassthroughTargets = []string{authority}
	raw, response := lab.connect(t, authority, "X-Agentplane-Subject: test/attacker\r\n")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT: %s", response.Status)
	}
	clientCredentials := ca.Issue(t, runtimeURI)
	clientTLS, err := clientCredentials.ClientTLSConfig(transport.HistoryIngressURI)
	if err != nil {
		t.Fatal(err)
	}
	client := tls.Client(raw, clientTLS)
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := client.Handshake(); err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodGet, "https://"+authority+"/private", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := request.Write(client); err != nil {
		t.Fatal(err)
	}
	answer, err := http.ReadResponse(bufio.NewReader(client), request)
	if err != nil {
		t.Fatal(err)
	}
	defer answer.Body.Close()
	body, err := io.ReadAll(answer.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "service-authenticated" {
		t.Fatalf("response: %q", body)
	}
	// The exception is exact: neither an unconfigured authority nor an
	// unauthenticated outer hop can reach the destination.
	_, refused := lab.connect(t, fixtureHost+":1", "")
	if refused.StatusCode == http.StatusOK {
		t.Fatal("unconfigured passthrough target admitted")
	}
	withoutSVID := lab.proxyClientTLS.Clone()
	withoutSVID.GetClientCertificate = nil
	withoutSVID.Certificates = nil
	noIdentity, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", lab.address, withoutSVID)
	if err == nil {
		defer noIdentity.Close()
		if err := noIdentity.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprintf(noIdentity, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", authority, authority); err == nil {
			answer, err := http.ReadResponse(bufio.NewReader(noIdentity), &http.Request{Method: http.MethodConnect})
			if err == nil && answer.StatusCode == http.StatusOK {
				t.Fatal("unauthenticated passthrough admitted")
			}
		}
	}

	// Passthrough does not use PolicyBindings, but revoking the Identity ends the open tunnel.
	if err := client.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	lab.index.Rules.DeleteIdentity(lab.workload.Identity.UID)
	_, err = client.Read(make([]byte, 1))
	var timeout net.Error
	if err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
		t.Fatalf("passthrough stayed open after Identity removal: %v", err)
	}
}

// failIdentityRead lets the real Identity source answer until a specific lookup fails; a nil err
// then reports the Identity as gone.
type failIdentityRead struct {
	auth.IdentityUIDReader
	remaining int
	err       error
}

func (r *failIdentityRead) GetIdentityUID(ctx context.Context, name string) (string, bool, error) {
	r.remaining--
	if r.remaining == 0 {
		return "", false, r.err
	}
	return r.IdentityUIDReader.GetIdentityUID(ctx, name)
}

func (r *failIdentityRead) GetIdentityName(ctx context.Context, uid string) (string, bool, error) {
	r.remaining--
	if r.remaining == 0 {
		return "", false, r.err
	}
	return r.IdentityUIDReader.GetIdentityName(ctx, uid)
}

func TestPassthroughIdentityRefusal(t *testing.T) {
	for _, phase := range []struct {
		name string
		read int
	}{{"initial", 1}, {"post-dial", 3}} {
		for _, failure := range []struct {
			name   string
			err    error
			status int
			reason decision.Reason
		}{
			{"unavailable", context.DeadlineExceeded, http.StatusBadGateway, decision.Unavailable},
			{"deleted", nil, http.StatusForbidden, decision.TokenRejected},
		} {
			t.Run(phase.name+"/"+failure.name, func(t *testing.T) {
				lab := newLabWith(t, 120*time.Second, 30*time.Second, func(identities auth.IdentityUIDReader) auth.IdentityUIDReader {
					return &failIdentityRead{IdentityUIDReader: identities, remaining: phase.read, err: failure.err}
				})
				server, _ := lab.upstream(t, fixtureHost, false, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
					t.Error("rejected tunnel forwarded a request")
				}))
				authority := fixtureHost + ":" + portOf(server)
				lab.proxy.options.TLSPassthroughTargets = []string{authority}
				_, response := lab.connect(t, authority, "")
				defer response.Body.Close()
				var got diagnostics.Refusal
				if err := json.Unmarshal([]byte(response.Header.Get(deniedHeader)), &got); err != nil {
					t.Fatal(err)
				}
				want := diagnostics.Refusal{Source: diagnostics.Egress, Reason: string(failure.reason)}
				if phase.name == "post-dial" {
					want.Stage, want.Cause = diagnostics.IdentityCheck, diagnostics.Failed
				}
				if response.StatusCode != failure.status || got != want {
					t.Errorf("CONNECT returned %s, %+v; want %+v", response.Status, got, want)
				}
				records := lab.records.all()
				if phase.name == "post-dial" {
					if len(records) != 2 || records[0].Outcome != decision.Allow {
						t.Fatalf("commit before dialing = %+v", records)
					}
					records = records[1:]
				}
				if len(records) != 1 || records[0].Outcome != decision.Deny || records[0].Reason == nil ||
					*records[0].Reason != failure.reason || records[0].Subject != nil {
					t.Fatalf("refusal audit = %+v", records)
				}
			})
		}
	}
}

type lockedLogBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *lockedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

func TestPassthroughLogsDestinationDialFailure(t *testing.T) {
	var logs lockedLogBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	lab := newLab(t)
	server, _ := lab.upstream(t, fixtureHost, false, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	port := portOf(server)
	server.Close()
	authority := fixtureHost + ":" + port
	lab.proxy.options.TLSPassthroughTargets = []string{authority}
	_, response := lab.connect(t, authority, "X-Private-Test: must-not-be-logged\r\n")
	defer response.Body.Close()
	if response.StatusCode != http.StatusBadGateway || response.Header.Get(deniedHeader) == "" {
		t.Fatalf("CONNECT = %s, %s", response.Status, response.Header.Get(deniedHeader))
	}
	for _, want := range []string{"egress passthrough CONNECT failed", `"stage":"dial_destination"`, fixtureHost, `"connection_id":`, "connection refused"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs lack %q: %s", want, logs.String())
		}
	}
	if strings.Contains(logs.String(), "must-not-be-logged") {
		t.Error("logged request header")
	}
}

func TestPassthroughRefusedDialReturnsSafeDetails(t *testing.T) {
	lab := newLab(t)
	server, _ := lab.upstream(t, fixtureHost, false, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	port := portOf(server)
	server.Close()
	authority := fixtureHost + ":" + port
	lab.proxy.options.TLSPassthroughTargets = []string{authority}
	_, response := lab.connect(t, authority, "")
	defer response.Body.Close()
	if response.StatusCode != http.StatusBadGateway || response.Header.Get(deniedHeader) == "" {
		t.Fatalf("CONNECT = %s, %s", response.Status, response.Header.Get(deniedHeader))
	}
	var detail diagnostics.Refusal
	if err := json.Unmarshal([]byte(response.Header.Get(diagnostics.Header)), &detail); err != nil {
		t.Fatalf("invalid JSON detail: %v", err)
	}
	if detail.Source != diagnostics.Egress || detail.Reason != diagnostics.Unavailable || detail.Stage != diagnostics.DestinationConnect || detail.Cause != diagnostics.ConnectionRefused {
		t.Fatalf("detail = %+v", detail)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil || !strings.Contains(string(body), "stage: destination-connect; cause: connection-refused") {
		t.Fatalf("body = %q, err = %v", body, err)
	}
}
