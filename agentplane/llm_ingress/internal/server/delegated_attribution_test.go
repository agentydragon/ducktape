package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/baggage"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// delegatedHeaders are a central sampler's headers for one inference call it makes for an Identity.
func delegatedHeaders(t *testing.T, identity auth.Identity, provenance *delegationpb.Delegation) http.Header {
	t.Helper()
	envelope := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: identity.Name, Uid: identity.UID}},
		Provenance:      provenance.GetProvenance(),
	}
	encoded, err := auth.EncodeDelegationHeader(envelope)
	if err != nil {
		t.Fatal(err)
	}
	return http.Header{
		auth.DelegationMetadataKey:      {encoded},
		"x-litellm-spend-logs-metadata": {`{"agentplane.identity":"forged","agentplane.session_id":"forged"}`},
		"baggage":                       {"litellm.metadata.spend_logs_metadata.agentplane.identity=forged,untrusted=value"},
	}
}

func sessionProvenance(sessionID string) *delegationpb.Delegation {
	return &delegationpb.Delegation{Provenance: &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: sessionID}}}
}

// A service actor proves only its own service identity. Attribution comes from the
// live effective Identity and Session envelope; the actor supplies no Pod claims.
func TestServiceSamplerDelegationOverMTLS(t *testing.T) {
	backend := newFakeLiteLLM(t)
	const policyNamespace = "test-service-ingress-policies"
	named := workloadauthtesting.NewWorkload(t, api, policyservice.ForTest(t, policyNamespace, peertls.SessionsURI), testNamespace, "service-sampled-owner")
	identity := named.Identity
	identities := identityViewOf(t, policyNamespace)
	callers := named.SVIDResolver(t, []string{testNamespace}, identities)
	c := testConfig(backend.URL)
	c.settings.CentralSamplerIdentityCallers = proto.Bool(true)
	c.settings.CentralSamplerServices = []string{peertls.CentralSamplerURI}
	c.settings.Attribution.Baggage = []*llmingressconfig.Field{
		claimField("litellm.metadata.spend_logs_metadata.agentplane.identity", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_IDENTITY),
		claimField("litellm.metadata.spend_logs_metadata.agentplane.session_id", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SESSION_ID),
		{Key: proto.String("litellm.metadata.spend_logs_metadata.agentplane.step_id"), Claim: llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_STEP_ID.Enum()},
		{Key: proto.String("litellm.metadata.spend_logs_metadata.agentplane.attempt_id"), Claim: llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_ATTEMPT_ID.Enum()},
		{Key: proto.String("litellm.metadata.spend_logs_metadata.agentplane.attempt_no"), Claim: llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_ATTEMPT_NO.Enum()},
	}
	handler, err := newIngressHandler(c, callers, identities, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	server := serveIngressTestHandler(t, handler)
	const stepID, attemptID = "00000000-0000-4000-8000-000000000101", "00000000-0000-4000-8000-000000000102"
	headers := delegatedHeaders(t, identity, sessionProvenance("00000000-0000-4000-8000-000000000077"))
	headers.Del("Authorization")
	headers.Set("x-codex-exclude", "tools,usage.attribution")
	headers.Set("x-agentplane-step-id", stepID)
	headers.Set("x-agentplane-attempt-id", attemptID)
	headers.Set("x-agentplane-attempt-no", "2")
	for _, tc := range []struct {
		name, actor string
		bearer      bool
		want        int
	}{
		{name: "allowed sampler", actor: peertls.CentralSamplerURI, want: http.StatusOK},
		{name: "wrong service", actor: peertls.ActionsURI, want: http.StatusForbidden},
		{name: "no certificate", want: http.StatusUnauthorized},
		{name: "bearer ambiguity", actor: peertls.CentralSamplerURI, bearer: true, want: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			callHeaders := headers.Clone()
			if tc.bearer {
				callHeaders.Set("Authorization", "Bearer test-token")
			}
			response, _ := request(t, server.client(t, tc.actor), http.MethodPost, server.URL+"/v1/responses", `{"model":"test"}`, callHeaders)
			if response.StatusCode != tc.want {
				t.Fatalf("status=%d,want=%d", response.StatusCode, tc.want)
			}
		})
	}
	client := server.client(t, peertls.CentralSamplerURI)
	for _, tc := range []struct {
		name    string
		headers http.Header
		want    int
	}{
		{"stale Identity", delegatedHeaders(t, auth.Identity{Name: identity.Name, UID: uuid.NewString()}, sessionProvenance(uuid.NewString())), http.StatusForbidden},
		{"Action provenance", delegatedHeaders(t, identity, &delegationpb.Delegation{Provenance: &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{RequestId: uuid.NewString(), ExecutionId: uuid.NewString()}}}), http.StatusForbidden},
		{"malformed envelope", http.Header{auth.DelegationMetadataKey: {"not base64 %%"}}, http.StatusUnauthorized},
		{"extra Session header", func() http.Header { h := headers.Clone(); h.Set("x-agentplane-session-id", uuid.NewString()); return h }(), http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, _ := request(t, client, http.MethodPost, server.URL+"/v1/responses", `{"model":"test"}`, tc.headers)
			if response.StatusCode != tc.want {
				t.Fatalf("status=%d,want=%d", response.StatusCode, tc.want)
			}
		})
	}
	// The same verified service receives no delegated grant when it is not configured.
	c.settings.CentralSamplerIdentityCallers = nil
	c.settings.CentralSamplerServices = nil
	ungranted, err := newIngressHandler(c, callers, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ungrantedServer := serveIngressTestHandler(t, ungranted)
	response, _ := request(t, ungrantedServer.client(t, peertls.CentralSamplerURI), http.MethodPost, ungrantedServer.URL+"/v1/responses", `{}`, headers)
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("ungranted actor status=%d, want forbidden", response.StatusCode)
	}
	forwarded := backend.snapshotRequests()
	if len(forwarded) != 1 {
		t.Fatalf("forwarded=%d", len(forwarded))
	}
	var claims map[string]string
	if err := json.Unmarshal([]byte(forwarded[0].headers.Get("x-litellm-spend-logs-metadata")), &claims); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"agentplane.identity": identity.Name, "agentplane.identity_uid": identity.UID, "agentplane.session_id": "00000000-0000-4000-8000-000000000077"}
	if !maps.Equal(claims, want) {
		t.Fatalf("claims=%v,want=%v", claims, want)
	}
	if forwarded[0].headers.Get(auth.DelegationMetadataKey) != "" || forwarded[0].headers.Get("Authorization") != "Bearer "+testBackendKey {
		t.Fatalf("actor credential or envelope forwarded: %v", forwarded[0].headers)
	}
	if got := forwarded[0].headers.Get("x-codex-exclude"); got != "tools,usage.attribution" {
		t.Fatalf("forwarded x-codex-exclude = %q", got)
	}
	verifiedBaggage, err := baggage.Parse(forwarded[0].headers.Get("baggage"))
	if err != nil {
		t.Fatal(err)
	}
	if verifiedBaggage.Member("litellm.metadata.spend_logs_metadata.agentplane.session_id").Value() != want["agentplane.session_id"] || verifiedBaggage.Member("untrusted").Value() != "" {
		t.Fatalf("unexpected delegated baggage %v", verifiedBaggage)
	}
	for key, value := range map[string]string{"step_id": stepID, "attempt_id": attemptID, "attempt_no": "2"} {
		if got := verifiedBaggage.Member("litellm.metadata.spend_logs_metadata.agentplane." + key).Value(); got != value {
			t.Fatalf("baggage %s = %q, want %q", key, got, value)
		}
	}
	for name := range forwarded[0].headers {
		if strings.HasPrefix(strings.ToLower(name), "x-agentplane-") {
			t.Fatalf("forwarded caller header %s", name)
		}
	}
}

// Only a delegating central sampler may name its provider call, in canonical form, once each.
func TestDelegatedClaimsProviderCallHeaders(t *testing.T) {
	const session, step, attempt = "00000000-0000-4000-8000-000000000201", "00000000-0000-4000-8000-00000000020a", "00000000-0000-4000-8000-00000000020b"
	sampler := verifiedCaller{sessionID: session}
	workload := verifiedCaller{claims: map[verifiedClaim]string{verifiedPodName: "pod"}}
	for _, tc := range []struct {
		name   string
		caller verifiedCaller
		header http.Header
		want   map[verifiedClaim]string
		status int
	}{
		{
			"sampler names the call", sampler,
			http.Header{"X-Agentplane-Step-Id": {step}, "X-Agentplane-Attempt-Id": {attempt}, "X-Agentplane-Attempt-No": {"3"}},
			map[verifiedClaim]string{verifiedSessionID: session, verifiedStepID: step, verifiedAttemptID: attempt, verifiedAttemptNo: "3"},
			0,
		},
		{"sampler without the headers", sampler, http.Header{}, map[verifiedClaim]string{verifiedSessionID: session}, 0},
		{"workload", workload, http.Header{"X-Agentplane-Step-Id": {step}}, nil, http.StatusForbidden},
		{"upper-case UUID", sampler, http.Header{"X-Agentplane-Step-Id": {strings.ToUpper(step)}}, nil, http.StatusBadRequest},
		{"not a UUID", sampler, http.Header{"X-Agentplane-Attempt-Id": {"attempt-1"}}, nil, http.StatusBadRequest},
		{"duplicate", sampler, http.Header{"X-Agentplane-Step-Id": {step, step}}, nil, http.StatusBadRequest},
		{"zero attempt", sampler, http.Header{"X-Agentplane-Attempt-No": {"0"}}, nil, http.StatusBadRequest},
		{"padded attempt", sampler, http.Header{"X-Agentplane-Attempt-No": {"01"}}, nil, http.StatusBadRequest},
		{"attempt beyond smallint", sampler, http.Header{"X-Agentplane-Attempt-No": {"32768"}}, nil, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, refusal := delegatedClaims(tc.header, tc.caller)
			if tc.status != 0 {
				if refusal == nil || refusal.status != tc.status {
					t.Fatalf("refusal=%v, want status %d", refusal, tc.status)
				}
				return
			}
			if refusal != nil || !maps.Equal(got, tc.want) {
				t.Fatalf("claims=%v refusal=%v, want %v", got, refusal, tc.want)
			}
		})
	}
}

// A configured session_id field names its own key in each destination, and a caller without a Session omits it.
func TestSessionIDSourceUsesConfiguredKeys(t *testing.T) {
	attribution := &llmingressconfig.Attribution{
		JsonHeaders: []*llmingressconfig.JsonHeader{{
			Name:   proto.String("x-test-verified"),
			Fields: []*llmingressconfig.Field{claimField("test.session", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SESSION_ID)},
		}},
		Baggage: []*llmingressconfig.Field{claimField("test.baggage.session", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SESSION_ID)},
		Headers: []*llmingressconfig.Field{claimField("x-test-session", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SESSION_ID)},
	}
	const sessionID = "00000000-0000-4000-8000-000000000088"
	withSession, err := verifiedRequestHeaders(nil, testBackendKey, attribution, map[verifiedClaim]string{verifiedSessionID: sessionID})
	if err != nil {
		t.Fatal(err)
	}
	if got := withSession.Get("x-test-verified"); got != `{"test.session":"`+sessionID+`"}` {
		t.Fatalf("JSON header = %q", got)
	}
	if got := withSession.Get("x-test-session"); got != sessionID {
		t.Fatalf("plain header = %q", got)
	}
	parsed, err := baggage.Parse(withSession.Get("baggage"))
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.Member("test.baggage.session").Value(); got != sessionID {
		t.Fatalf("baggage member = %q", got)
	}
	withoutSession, err := verifiedRequestHeaders(nil, testBackendKey, attribution, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := withoutSession.Get("x-test-verified"); got != "{}" {
		t.Fatalf("JSON header without Session = %q", got)
	}
	if _, present := withoutSession["X-Test-Session"]; present {
		t.Fatalf("plain header without Session = %v", withoutSession)
	}
	forged := http.Header{"X-Test-Session": {"forged"}, "X-Other": {"kept"}}
	dropUntrustedRequestHeaders(forged, attribution)
	if forged.Get("x-test-session") != "" || forged.Get("x-other") != "kept" {
		t.Fatalf("caller copy of a configured plain header survived: %v", forged)
	}
}

// The ingress sets a configured plain header from the Session, and removes, warns about and counts the
// caller's own copy.
func TestConfiguredPlainHeaderReplacesCallerCopy(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	backend := newFakeLiteLLM(t)
	const policyNamespace = "test-plain-header-policies"
	named := workloadauthtesting.NewWorkload(t, api, policyservice.ForTest(t, policyNamespace, peertls.SessionsURI), testNamespace, "plain-header-owner")
	identities := identityViewOf(t, policyNamespace)
	callers := named.SVIDResolver(t, []string{testNamespace}, identities)
	c := testConfig(backend.URL)
	c.settings.CentralSamplerServices = []string{peertls.CentralSamplerURI}
	c.settings.Attribution.Headers = []*llmingressconfig.Field{claimField("x-litellm-session-id", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SESSION_ID)}
	var logs bytes.Buffer
	handler, err := newIngressHandler(c, callers, identities, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	server := serveIngressTestHandler(t, handler)
	const sessionID = "00000000-0000-4000-8000-000000000099"
	headers := delegatedHeaders(t, named.Identity, sessionProvenance(sessionID))
	headers.Set("x-litellm-session-id", "forged")
	response, _ := request(t, server.client(t, peertls.CentralSamplerURI), http.MethodPost, server.URL+"/v1/responses", `{"model":"test"}`, headers)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", response.StatusCode)
	}
	forwarded := backend.snapshotRequests()
	if len(forwarded) != 1 || forwarded[0].headers.Get("x-litellm-session-id") != sessionID {
		t.Fatalf("forwarded session header: %v", forwarded)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "header=x-litellm-session-id") {
		t.Fatalf("no warning naming the header: %s", logs.String())
	}
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "agentplane_llm_ingress_caller_attribution_headers_stripped_total" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				total += point.Value
			}
		}
	}
	if total != 1 {
		t.Fatalf("stripped-header count = %d, want 1", total)
	}
}

// strip_headers removes the named caller headers whatever their spelling, reports each once, and leaves the rest.
func TestStripHeadersRemovesNamedCallerHeaders(t *testing.T) {
	attribution := &llmingressconfig.Attribution{
		Headers:      []*llmingressconfig.Field{claimField("x-litellm-session-id", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SESSION_ID)},
		StripHeaders: []string{"x-litellm-trace-id", "session-id"},
	}
	headers := http.Header{"X-Litellm-Trace-Id": {"forged"}, "Session-Id": {"forged"}, "X-Litellm-Session-Id": {"forged"}, "X-Other": {"kept"}}
	headers["x-litellm-trace-id"] = []string{"second spelling"}
	stripped := dropUntrustedRequestHeaders(headers, attribution)
	if !slices.Equal(stripped, []string{"session-id", "x-litellm-session-id", "x-litellm-trace-id"}) {
		t.Fatalf("stripped = %v", stripped)
	}
	if len(headers) != 1 || headers.Get("x-other") != "kept" {
		t.Fatalf("remaining headers = %v", headers)
	}
}
