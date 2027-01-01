package proxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/informer"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policytest"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"golang.org/x/net/http2"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestLivePolicyRevocationClosesIdleKubernetesWatchesOnEachReplica(t *testing.T) {
	settings := revocationSettings(t)
	l := newLab(t)
	const account = "k8s-account"
	const revokedPath = "/api/v1/namespaces/revoked/configmaps"
	const retainedPath = "/api/v1/namespaces/retained/configmaps"
	const event = "{\"type\":\"BOOKMARK\",\"object\":{\"metadata\":{\"resourceVersion\":\"1\"}}}\n"
	const replicas = 2
	credentialResponse, err := l.policy.Manager().CreateEgressCredential(t.Context(), &policypb.CreateEgressCredentialRequest{
		Name: account,
		Spec: &policypb.EgressCredentialSpec{
			Description: "test Kubernetes account",
			Source: &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_KubernetesServiceAccount_{
				KubernetesServiceAccount: &policypb.EgressCredentialSpec_Source_KubernetesServiceAccount{Namespace: "accounts", Name: "diagnostics"},
			}},
			Targets: []*policypb.EgressCredentialSpec_Target{{Method: "schemeToken", Header: "Authorization", Scheme: "Bearer"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	credentialUID := credentialResponse.GetRecord().GetIdentity().GetUid()
	revocableRule := rule(revokedPath, account)
	revocableRule.GetHttp().CredentialRef.Uid = credentialUID
	retainedRule := rule(retainedPath, account)
	retainedRule.GetHttp().CredentialRef.Uid = credentialUID
	l.policy.SeedDatabasePolicySet(t, "revocable", &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{revocableRule}})
	l.policy.SeedDatabasePolicySet(t, "retained", &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{retainedRule}})
	identity := l.workload.Subject.Identity
	subject := &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identity.UID}}}
	retainedSet := l.policy.DatabasePolicySet(t, "retained")
	l.policy.SeedDatabasePolicyBinding(t, "a-retained", &resourcepb.PolicyBindingSpec{
		Subject: subject, PolicySetRefs: []*resourcepb.SetReference{{Uid: string(retainedSet.GetIdentity().GetUid())}},
	})
	l.policy.GrantIdentityPolicy(t, identity, "retained", "revocable")

	type watch struct {
		reader   *bufio.Reader
		canceled chan struct{}
	}
	var revoked, retained [replicas]watch
	for n := range replicas {
		revoked[n].canceled = make(chan struct{})
		retained[n].canceled = make(chan struct{})
	}
	sendNext := make(chan struct{})
	upstream, _ := l.upstream(t, fixtureHost, true, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n, err := strconv.Atoi(req.URL.Query().Get("replica"))
		if err != nil || n < 0 || n >= replicas || req.URL.Query().Get("watch") != "true" ||
			req.Header.Get("Authorization") != "Bearer proxy-token" ||
			req.Header.Get("Impersonate-User") != "system:serviceaccount:accounts:diagnostics" {
			t.Error("upstream did not receive the expected impersonated watch")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		relayed := revoked[n].canceled
		if req.URL.Path == retainedPath {
			relayed = retained[n].canceled
		}
		defer close(relayed)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, event)
		w.(http.Flusher).Flush()
		select {
		case <-req.Context().Done():
			return
		case <-sendNext:
			_, _ = fmt.Fprint(w, event)
			w.(http.Flusher).Flush()
		}
		<-req.Context().Done()
	}))
	port := portOf(upstream)
	portNumber, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	var addresses [replicas]string
	var clients [replicas]*http2.ClientConn
	var indexes [replicas]*policy.Index
	var opaque [replicas]net.Conn
	opaqueAuthority := "opaque.test:" + port
	for n := range replicas {
		index := policy.NewIndex()
		indexes[n] = index
		index.LocalAPIServer = &policy.APIServer{Host: fixtureHost, Port: portNumber, Token: func() (string, error) { return "proxy-token", nil }}
		watcher, err := informer.New(testKubernetes(t).Config, informer.Config{
			Index: index, RulesNamespace: policyNamespace, CredentialsNamespace: "test-revocation-secrets",
			Identities: l.policy.View(), PolicyService: l.policy.Policy(),
		})
		if err != nil {
			t.Fatal(err)
		}
		kubeapiserver.RunUntilCleanup(t, watcher.Run)
		options := l.options
		options.Policy = index
		options.TLSPassthroughTargets = []string{opaqueAuthority}
		_, addresses[n] = startProxy(t, "127.0.0.1:0", options, l.proxyTLS)
		eventually.Within(t, settings.SetupTimeout, func() (bool, string) {
			return index.Health.Available(), fmt.Sprintf("replica %d unavailable: %+v", n, index.Health.Status())
		})
		_, clients[n] = l.tunnelAt(t, addresses[n], l.proxyClientTLS, port, true, "")
		socket, response := connectAt(t, addresses[n], l.proxyClientTLS, opaqueAuthority, "")
		if response.StatusCode != http.StatusOK {
			t.Fatalf("opaque CONNECT: %s", response.Status)
		}
		opaque[n] = socket
	}
	watchRequest := func(ctx context.Context, path string, replica int) *http.Request {
		req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("https://%s:%s%s?watch=true&replica=%d", fixtureHost, port, path, replica), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+resources.Placeholder(account))
		return req
	}
	startWatch := func(n int, path string) *bufio.Reader {
		t.Helper()
		response, err := clients[n].RoundTrip(watchRequest(t.Context(), path, n))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { response.Body.Close() })
		if response.StatusCode != http.StatusOK {
			t.Fatalf("watch %s: %s", path, response.Status)
		}
		reader := bufio.NewReader(response.Body)
		setup, cancel := context.WithTimeout(t.Context(), settings.SetupTimeout)
		defer cancel()
		if line, err := readWatchLine(setup, reader); line != event || err != nil {
			t.Fatalf("first event: %q, %v", line, err)
		}
		return reader
	}
	for n := range replicas {
		revoked[n].reader = startWatch(n, revokedPath)
		retained[n].reader = startWatch(n, retainedPath)
	}

	assertAborted := func(ctx context.Context, watch watch) {
		t.Helper()
		if line, err := readWatchLine(ctx, watch.reader); line != "" || err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("watch did not abort: %q, %v", line, err)
		}
		select {
		case <-watch.canceled:
		case <-ctx.Done():
			t.Fatal("upstream watch was not canceled")
		}
	}
	l.policy.DeleteDatabasePolicyBinding(t, "a-retained")
	caller := policySubject(l.workload.Subject)
	for n, index := range indexes {
		eventually.Within(t, settings.PolicyChangeBound, func() (bool, string) {
			bindings := index.Rules.Bindings(caller)
			removed := !slices.ContainsFunc(bindings, func(grant reader.BindingResolution[resources.Rule]) bool {
				return grant.Binding.GetIdentity().GetName() == "a-retained"
			})
			return index.Health.Available() && removed, fmt.Sprintf("replica %d did not observe deletion with healthy watches", n)
		})
	}
	set := l.policy.DatabasePolicySet(t, "revocable")
	set.Spec.Grants[0].GetHttp().Paths = []string{"/other"}
	revocation, stopRevocation := context.WithTimeout(t.Context(), settings.PolicyChangeBound)
	defer stopRevocation()
	l.policy.UpdateDatabasePolicySet(t, set)
	for n := range replicas {
		assertAborted(revocation, revoked[n])
		response, err := clients[n].RoundTrip(watchRequest(revocation, revokedPath, n))
		if err != nil {
			t.Fatalf("revocation closed replica %d's still-authorized CONNECT: %v", n, err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("replica %d admitted a new revoked watch: %s", n, response.Status)
		}
	}
	close(sendNext)
	for n := range replicas {
		if line, err := readWatchLine(revocation, retained[n].reader); line != event || err != nil {
			t.Fatalf("replica %d lost the watch still granted by the Identity-owned binding: %q, %v", n, line, err)
		}
	}
	if err := revocation.Err(); err != nil {
		t.Fatalf("rule revocation exceeded %s: %v", settings.PolicyChangeBound, err)
	}

	identityRevocation, stopIdentityRevocation := context.WithTimeout(t.Context(), settings.PolicyChangeBound)
	defer stopIdentityRevocation()
	l.policy.DeleteOutOfBandAndWait(t, identity)
	for n := range replicas {
		assertAborted(identityRevocation, retained[n])
		// This CONNECT never used the bindings that were removed with the Identity.
		deadline, _ := identityRevocation.Deadline()
		if err := opaque[n].SetReadDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		_, err := opaque[n].Read(make([]byte, 1))
		var timeout net.Error
		if err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
			t.Fatalf("replica %d kept the opaque CONNECT after Identity removal: %v", n, err)
		}
		_, response := connectAtWithin(t, identityRevocation, addresses[n], l.proxyClientTLS, fixtureHost+":"+port, "")
		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("replica %d admitted a new tunnel for the deleted Identity: %s", n, response.Status)
		}
	}
	if err := identityRevocation.Err(); err != nil {
		t.Fatalf("Identity revocation exceeded %s: %v", settings.PolicyChangeBound, err)
	}
}

func TestActiveRequestRevokedWhenPinnedCredentialUIDChanges(t *testing.T) {
	l := newLab(t)
	credential := keyCredential
	credential.UID = "00000000-0000-4000-8000-000000000001"
	l.index.PutCredential(credential)
	watchRule := rule("/watch", credential.Name)
	watchRule.GetHttp().CredentialRef.Uid = credential.UID
	l.allow(watchRule)
	canceled := make(chan struct{})
	upstream, _ := l.upstream(t, fixtureHost, true, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer close(canceled)
		fmt.Fprintln(w, "watch event")
		w.(http.Flusher).Flush()
		<-req.Context().Done()
	}))
	port := portOf(upstream)
	_, client := l.tunnel(t, port, true)
	req := request(t.Context(), port, "/watch", true, nil)
	req.Header.Set("x-api-key", credential.Placeholder())
	response, err := client.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	ctx := bounded(t)
	if line, err := readWatchLine(ctx, reader); err != nil || line != "watch event\n" {
		t.Fatalf("first watch event = %q, %v", line, err)
	}
	credential.UID = "00000000-0000-4000-8000-000000000002"
	l.index.PutCredential(credential)
	if line, err := readWatchLine(ctx, reader); line != "" || err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("old request remained active: %q, %v", line, err)
	}
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("upstream request was not canceled")
	}
}

func readWatchLine(ctx context.Context, reader *bufio.Reader) (string, error) {
	type result struct {
		line string
		err  error
	}
	read := make(chan result, 1)
	go func() {
		line, err := reader.ReadString('\n')
		read <- result{line, err}
	}()
	select {
	case got := <-read:
		return got.line, got.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestStalePolicyStreamLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const cutoff = 10 * time.Second
		index := policy.NewIndex()
		index.Health.MarkSynced()
		p := &Proxy{options: Options{Policy: index, StalePolicyCutoff: cutoff}}
		aborted := make(chan struct{})
		allow := func(bool) bool { return true }
		active, stop, ok := p.track(t.Context(), allow, func() { close(aborted) })
		if !ok {
			t.Fatal("stream refused")
		}
		defer stop()
		index.Health.RecordFailure(reader.PolicyBindings, errors.New("disconnected"))
		synctest.Wait()
		if _, _, reason := p.trackWithReason(t.Context(), allow, func() {}); reason != "policy_unavailable" {
			t.Fatalf("new request during outage: %q", reason)
		}
		time.Sleep(cutoff / 2)
		index.Health.RecordSuccess(reader.PolicyBindings)
		synctest.Wait()
		time.Sleep(cutoff)
		if active.Err() != nil {
			t.Fatal("a fresh snapshot did not cancel the old cutoff")
		}
		index.Health.RecordFailure(reader.PolicyBindings, errors.New("lost again"))
		time.Sleep(cutoff / 2)
		index.Health.RecordFailure(reader.PolicySets, errors.New("overlapping outage"))
		index.Health.RecordSuccess(reader.PolicyBindings)
		time.Sleep(cutoff/2 - time.Nanosecond)
		synctest.Wait()
		if active.Err() != nil {
			t.Fatal("stream cut before the deadline")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		select {
		case <-aborted:
		default:
			t.Fatal("stream survived the continuous outage cutoff")
		}
		if got := p.staleDisconnects.Load(); got != 1 {
			t.Fatalf("forced disconnects = %d, want 1", got)
		}
	})
}

func TestStalePolicyClosesOpenStream(t *testing.T) {
	l := newLab(t)
	l.options.StalePolicyCutoff = 500 * time.Millisecond
	l.start(t, "127.0.0.1:0")
	canceled := make(chan struct{})
	upstream, _ := l.upstream(t, fixtureHost, true, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer close(canceled)
		fmt.Fprintln(w, "connected")
		w.(http.Flusher).Flush()
		<-req.Context().Done()
	}))
	port := portOf(upstream)
	_, client := l.tunnel(t, port, true)
	ctx := bounded(t)
	response, err := client.RoundTrip(request(ctx, port, "/stream", true, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	stream := bufio.NewReader(response.Body)
	if line, err := readWatchLine(ctx, stream); err != nil || line != "connected\n" {
		t.Fatalf("opening stream: %q, %v", line, err)
	}
	failWatch(l, reader.PolicyBindings)
	if line, err := readWatchLine(ctx, stream); line != "" || err == nil || ctx.Err() != nil {
		t.Fatalf("expected stream abort: %q, %v", line, err)
	}
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("upstream still running after stale cutoff")
	}
}

func TestKnownExpiryClosesIdleConnectDuringWatchOutage(t *testing.T) {
	settings := revocationSettings(t)
	l := newLab(t)
	socket, response := l.connect(t, fixtureHost+":443", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT: %s", response.Status)
	}
	expires := time.Now().Add(settings.BindingLifetime)
	l.index.Rules.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "runner", Namespace: policyNamespace},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: string(l.workload.Identity.UID)}}},
			PolicySetRefs: policytest.SetRefs("egress"),
			ExpiresAt:     timestamppb.New(expires),
		},
	})
	failWatch(l, reader.PolicyBindings)
	latest := expires.Add(settings.KnownExpiryBound)
	if err := socket.SetReadDeadline(latest); err != nil {
		t.Fatal(err)
	}
	_, err := socket.Read(make([]byte, 1))
	var timeout net.Error
	observed := time.Now()
	if err == nil || (errors.As(err, &timeout) && timeout.Timeout()) || observed.Before(expires) || observed.After(latest) {
		t.Fatalf("expected the idle CONNECT to close between %v and %v, got %v at %v", expires, latest, err, observed)
	}
	// Restore watch health without any new policy and verify the expired binding still grants nothing.
	l.index.Health.RecordSuccess(reader.PolicyBindings)
	_, response = l.connect(t, fixtureHost+":443", "")
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("expired binding admitted a new CONNECT: %s", response.Status)
	}
}

func TestRevocationCheckObservesConcurrentChangeAndStopsWithHandler(t *testing.T) {
	index := policy.NewIndex()
	index.Health.MarkSynced()
	proxy := &Proxy{options: Options{Policy: index}}
	checked := 0
	_, stop, ok := proxy.track(t.Context(), func(bool) bool {
		checked++
		if checked == 1 {
			// An allow result based on an old read must not start forwarding.
			index.Rules.DeleteBinding("revoked")
			return true
		}
		return false
	}, func() { t.Error("unadmitted flow was aborted") })
	if ok || stop != nil || checked != 2 {
		t.Fatalf("concurrent update: admitted=%v, checks=%d", ok, checked)
	}

	ctx, stop, ok := proxy.track(t.Context(), func(known bool) bool {
		if known {
			t.Error("a completed flow was checked after its handler returned")
		}
		return true
	}, func() {
		t.Error("a completed flow was interrupted")
	})
	if !ok {
		t.Fatal("flow refused")
	}
	stop()
	if ctx.Err() == nil {
		t.Fatal("completed handler left its tracked context live")
	}
	index.Rules.DeleteBinding("revoked")
}

func TestIdentityTrackingFailureReasons(t *testing.T) {
	index := policy.NewIndex()
	index.Health.MarkSynced()
	proxy := &Proxy{options: Options{Policy: index}}
	_, _, reason := proxy.trackWithReason(t.Context(), func(bool) bool { return false }, func() {})
	if reason != "identity_unknown" {
		t.Fatalf("unknown identity: %q", reason)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, reason = proxy.trackWithReason(ctx, func(bool) bool { return false }, func() {})
	if reason != "request_canceled" {
		t.Fatalf("canceled: %q", reason)
	}
	deadline, cancelDeadline := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancelDeadline()
	_, _, reason = proxy.trackWithReason(deadline, func(bool) bool { return false }, func() {})
	if reason != "request_deadline" {
		t.Fatalf("deadline: %q", reason)
	}
	unavailable := &Proxy{options: Options{Policy: policy.NewIndex()}}
	_, _, reason = unavailable.trackWithReason(t.Context(), func(bool) bool { return true }, func() {})
	if reason != "policy_unavailable" {
		t.Fatalf("unavailable policy: %q", reason)
	}
}
