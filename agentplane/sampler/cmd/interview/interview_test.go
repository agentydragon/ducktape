package main

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	tlstest "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
)

func fixture(origin string) *sessionstore.StoredProviderRequest {
	headers := responses.Headers(responses.DialectLite, false)
	headers["x-codex-exclude"] = "tools,usage.attribution"
	return &sessionstore.StoredProviderRequest{
		Kind: sessionstore.PendingIntentSampling, API: protocol.APIStyleResponses,
		ProviderModel: "fixture", Connection: "llm-ingress", Method: http.MethodPost,
		URL: origin + "/v1/responses", Headers: headers,
		Body: []byte(`{"model":"fixture","stream":true,"store":false,"instructions":"pinned",
			"tools":[{"type":"function","name":"exec","parameters":{"type":"object"}}],
			"reasoning":{"effort":"high"},"input":[
			{"type":"message","role":"developer","content":"first"},
			{"type":"reasoning","encrypted_content":"opaque","extension":9007199254740993},
			{"type":"function_call","name":"exec","call_id":"c1","arguments":"{}"},
			{"type":"function_call_output","call_id":"c1","output":"result"}]}`),
	}
}

func TestOneQuestionOnOriginalRequest(t *testing.T) {
	var calls atomic.Int32
	var body []byte
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "" ||
			r.Header.Get("x-openai-internal-codex-responses-lite") != "true" || r.Header.Get("x-codex-exclude") != "tools,usage.attribution" {
			t.Error("unexpected interview route or headers")
		}
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"type":"response.output_item.done","item":{"type":"reasoning","id":"r","encrypted_content":"opaque","summary":[{"text":"hidden"}]}}

data: {"type":"response.output_item.done","item":{"type":"message","id":"m","role":"assistant","content":[{"type":"output_text","text":"one "},{"type":"output_text","text":"answer"}]}}

data: {"type":"response.completed","response":{"status":"completed"}}

`)
	}))
	t.Cleanup(server.Close)
	ca := tlstest.NewCA(t)
	uri, err := (workloadid.ID{Namespace: "fixture", Name: "interview", CredentialID: "credential-id"}).URI()
	if err != nil {
		t.Fatal(err)
	}
	leaf := ca.Issue(t, peertls.LLMIngressURI)
	server.TLS, err = leaf.WorkloadServerTLSConfig(peertls.LLMIngressURI)
	if err != nil {
		t.Fatal(err)
	}
	server.TLS.Certificates = []tls.Certificate{tlstest.LoadCertificate(t, leaf)}
	server.StartTLS()
	client, err := ingressClient(ca.Issue(t, uri))
	if err != nil {
		t.Fatal(err)
	}
	job := interview{baseURL: server.URL, model: "fixture", question: "Why?"}
	got, err := job.ask(t.Context(), client, fixture(server.URL))
	server.Close()
	if err != nil || got != "one answer" || calls.Load() != 1 {
		t.Fatalf("answer=%q calls=%d error=%v", got, calls.Load(), err)
	}
	wire := jsonassert.Decode[map[string]json.RawMessage](t, body)
	input := jsonassert.Decode[[]json.RawMessage](t, wire["input"])
	last := jsonassert.Decode[responses.Item](t, input[len(input)-1])
	if last.Type != responses.ItemMessage || last.Role != responses.RoleUser || jsonassert.Decode[string](t, last.Content) != introduction+job.question {
		t.Fatal("missing interview user message")
	}
	wire["input"], _ = json.Marshal(input[:len(input)-1])
	original, _ := json.Marshal(wire)
	jsonassert.RequireEqual(t, original, fixture(server.URL).Body)
}

func TestRejectBeforeDispatch(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	for name, change := range map[string]func(*sessionstore.StoredProviderRequest){
		"compaction":     func(s *sessionstore.StoredProviderRequest) { s.Kind = sessionstore.PendingIntentCompaction },
		"wrong URL":      func(s *sessionstore.StoredProviderRequest) { s.URL += "/other" },
		"wrong model":    func(s *sessionstore.StoredProviderRequest) { s.ProviderModel = "other" },
		"unknown header": func(s *sessionstore.StoredProviderRequest) { s.Headers["authorization"] = "historical" },
		"continuation": func(s *sessionstore.StoredProviderRequest) {
			s.Body = []byte(`{"model":"fixture","stream":true,"previous_response_id":"id","input":[{"type":"message"}]}`)
		},
		"external item": func(s *sessionstore.StoredProviderRequest) {
			s.Body = []byte(`{"model":"fixture","stream":true,"input":[{"type":"item_reference","id":"id"}]}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			req := fixture(server.URL)
			change(req)
			job := interview{baseURL: server.URL, model: "fixture", question: "Why?"}
			if _, err := job.ask(t.Context(), server.Client(), req); err == nil || calls.Load() != 0 {
				t.Fatal("expected rejection before dispatch")
			}
		})
	}
}

func TestNoRetryOrPartialAnswer(t *testing.T) {
	const message = "data: " + `{"type":"response.output_item.done","item":{"id":"m","type":"message","role":"assistant","content":[{"type":"output_text","text":"private"}]}}` + "\n\n"
	for name, stream := range map[string]string{
		"provider error": "",
		"truncated":      message,
		"tool call": message + `data: {"type":"response.output_item.done","item":{"type":"function_call","id":"f","name":"exec","arguments":"{}","call_id":"c"}}

data: {"type":"response.completed","response":{"status":"completed"}}

`,
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if stream == "" {
					http.Error(w, "private", http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, stream)
			}))
			defer server.Close()
			job := interview{baseURL: server.URL, model: "fixture", question: "Why?"}
			got, err := job.ask(t.Context(), server.Client(), fixture(server.URL))
			if got != "" || err == nil || strings.Contains(err.Error(), "private") || calls.Load() != 1 {
				t.Fatalf("unexpected failure handling: answer=%q err=%v calls=%d", got, err, calls.Load())
			}
		})
	}
}
