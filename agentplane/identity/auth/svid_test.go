package auth_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestSVIDResolvesTheRecordsSubjectAndPod(t *testing.T) {
	for _, binding := range []string{"Pod", "VMI"} {
		t.Run(binding, func(t *testing.T) {
			policy, workload, leaf := svidWorkload(t)
			want := workload.Subject
			if binding == "VMI" {
				// A VMI's caller Pod is its virt-launcher Pod, which the owner names in spec.pod.
				record := workload.Record
				record.Spec.Binding = &workloadapi.Binding{VMIUID: types.UID(uuid.NewString())}
				record.Spec.Pod = &workloadapi.PodRef{Name: "test-launcher", UID: types.UID(uuid.NewString())}
				if err := workload.Objects.Update(t.Context(), record); err != nil {
					t.Fatal(err)
				}
				leaf.URIs[0] = mustURL(t, workload.Issue(t, "cccccccccccccccccccccccccccccccc"))
				want.PodName, want.PodUID = record.Spec.Pod.Name, string(record.Spec.Pod.UID)
			}
			resolver, err := auth.NewSVIDResolver(workload.Objects, []string{workload.Sandbox.Namespace}, policy.View())
			if err != nil {
				t.Fatal(err)
			}
			got, err := resolver.ResolveVerifiedLeaf(t.Context(), leaf)
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("principal = %#v, want %#v", got, want)
			}
		})
	}
}

// A standing workload's record has no owner and no binding: it proves its subject and no Pod, and a
// direct workload boundary admits it without one.
func TestSVIDResolvesAStandingWorkloadWithoutAPod(t *testing.T) {
	policy, workload, leaf := svidWorkload(t)
	record := workload.Record
	record.OwnerReferences, record.Spec.Binding, record.Spec.Pod = nil, nil, nil
	if err := workload.Objects.Update(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	leaf.URIs[0] = mustURL(t, workload.Issue(t, "dddddddddddddddddddddddddddddddd"))
	svids, err := auth.NewSVIDResolver(workload.Objects, []string{workload.Sandbox.Namespace}, policy.View())
	if err != nil {
		t.Fatal(err)
	}
	want := workload.Subject
	want.PodName, want.PodUID = "", ""
	want.Workload.Owner = auth.NoController{}
	if got, err := svids.ResolveVerifiedLeaf(t.Context(), leaf); err != nil || got != want {
		t.Fatalf("principal = %#v, %v; want %#v", got, err, want)
	}

	ctx := peer.NewContext(t.Context(), &peer.Peer{AuthInfo: credentials.TLSInfo{
		State: tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}},
	}})
	caller, err := svids.ResolveSubject(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if caller != want {
		t.Fatalf("caller = %#v, want standing Identity subject %#v", caller, want)
	}
}

// An Identity subject resolves only for a verifier given the policy namespace, and only while the
// Identity is the incarnation the record names.
func TestSVIDResolvesAnIdentitySubject(t *testing.T) {
	policy := policyservice.NewFromConfig(t, api.Config, testPolicyNamespace, peertls.SessionsURI)
	workload := workloadauthtesting.NewIdentityWorkload(t, api, policy, "svid-"+uuid.NewString(), "sandbox-"+uuid.NewString())
	leaf := &x509.Certificate{URIs: []*url.URL{mustURL(t, workload.URI)}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	svids, err := auth.NewSVIDResolver(workload.Objects, []string{workload.Sandbox.Namespace}, policy.View())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := svids.ResolveVerifiedLeaf(t.Context(), leaf); err != nil || got != workload.Subject {
		t.Fatalf("subject = %#v, %v; want %#v", got, err, workload.Subject)
	}
	// A standing workload's record has no owner to pin it to.
	record := workload.Record
	record.OwnerReferences, record.Spec.Binding, record.Spec.Pod = nil, nil, nil
	if err := workload.Objects.Update(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	leaf.URIs[0] = mustURL(t, workload.Issue(t, "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"))
	standing := auth.IdentityPrincipal{Identity: workload.Subject.Identity, Workload: workload.Subject.Workload}
	standing.Workload.Owner = auth.NoController{}
	if got, err := svids.ResolveVerifiedLeaf(t.Context(), leaf); err != nil || got != standing {
		t.Fatalf("standing subject = %#v, %v; want %#v", got, err, standing)
	}
	policy.DeleteOutOfBandAndWait(t, workload.Subject.Identity)
	if _, err := svids.ResolveVerifiedLeaf(t.Context(), leaf); !errors.Is(err, auth.ErrInvalidBearer) {
		t.Fatalf("a deleted Identity's credential resolved: %v", err)
	}
}

func TestSVIDRefusesRevokedOrIncompleteWorkloads(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*testing.T, *policyservice.Fixture, workloadauthtesting.Workload, *x509.Certificate)
	}{
		{"another record", func(_ *testing.T, _ *policyservice.Fixture, w workloadauthtesting.Workload, c *x509.Certificate) {
			c.URIs[0].Path = "/" + w.Record.Namespace + "/replaced/" + w.Record.Status.CredentialID
		}},
		{"rotated credential", func(t *testing.T, _ *policyservice.Fixture, w workloadauthtesting.Workload, _ *x509.Certificate) {
			w.Issue(t, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
		}},
		{"Sandbox URI form", func(_ *testing.T, _ *policyservice.Fixture, w workloadauthtesting.Workload, c *x509.Certificate) {
			c.URIs[0].Path = "/environment-runtime/" + w.Record.Namespace + "/" + string(w.Sandbox.UID) + "/" + w.Record.Status.CredentialID
		}},
		{"cleared binding", func(t *testing.T, _ *policyservice.Fixture, w workloadauthtesting.Workload, _ *x509.Certificate) {
			w.Record.Spec.Binding, w.Record.Spec.Pod = nil, nil
			if err := w.Objects.Update(t.Context(), w.Record); err != nil {
				t.Fatal(err)
			}
		}},
		{"revoked record", func(t *testing.T, _ *policyservice.Fixture, w workloadauthtesting.Workload, _ *x509.Certificate) {
			w.Revoke(t)
		}},
		{"expired leaf", func(_ *testing.T, _ *policyservice.Fixture, _ workloadauthtesting.Workload, c *x509.Certificate) {
			c.NotAfter = time.Now().Add(-time.Minute)
		}},
		{"not yet valid leaf", func(_ *testing.T, _ *policyservice.Fixture, _ workloadauthtesting.Workload, c *x509.Certificate) {
			c.NotBefore = time.Now().Add(time.Minute)
		}},
		{"server-only leaf", func(_ *testing.T, _ *policyservice.Fixture, _ workloadauthtesting.Workload, c *x509.Certificate) {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		}},
		{"other trust domain", func(_ *testing.T, _ *policyservice.Fixture, _ workloadauthtesting.Workload, c *x509.Certificate) {
			c.URIs[0].Host = "another-domain"
		}},
		{"deleted subject", func(t *testing.T, policy *policyservice.Fixture, w workloadauthtesting.Workload, _ *x509.Certificate) {
			policy.DeleteOutOfBandAndWait(t, auth.Identity{Name: w.Identity.Name, UID: string(w.Identity.UID)})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			policy, workload, leaf := svidWorkload(t)
			test.change(t, policy, workload, leaf)
			resolver, err := auth.NewSVIDResolver(workload.Objects, []string{workload.Sandbox.Namespace}, policy.View())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := resolver.ResolveVerifiedLeaf(t.Context(), leaf); !errors.Is(err, auth.ErrInvalidBearer) {
				t.Fatalf("authentication = %v, want invalid credential", err)
			}
		})
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func accountUID(t *testing.T, objects client.Client, sandbox *sandboxapi.Sandbox) string {
	t.Helper()
	var account corev1.ServiceAccount
	if err := objects.Get(t.Context(), client.ObjectKeyFromObject(sandbox), &account); err != nil {
		t.Fatal(err)
	}
	return string(account.UID)
}

func svidWorkload(t *testing.T) (*policyservice.Fixture, workloadauthtesting.Workload, *x509.Certificate) {
	t.Helper()
	policy := policyservice.NewFromConfig(t, api.Config, testPolicyNamespace, peertls.SessionsURI)
	workload := workloadauthtesting.NewIdentityWorkload(t, api, policy, "svid-"+uuid.NewString(), "sandbox-"+uuid.NewString()).Workload
	leaf := &x509.Certificate{URIs: []*url.URL{mustURL(t, workload.URI)}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	return policy, workload, leaf
}

// Direct SVID users must retain the same ambiguity rejection as configured listeners.
func TestDirectSVIDRejectsCredentialMetadataAndRevalidates(t *testing.T) {
	policy, workload, leaf := svidWorkload(t)
	svids, err := auth.NewSVIDResolver(workload.Objects, []string{workload.Sandbox.Namespace}, policy.View())
	if err != nil {
		t.Fatal(err)
	}
	ctx := peer.NewContext(t.Context(), &peer.Peer{AuthInfo: credentials.TLSInfo{
		State: tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}},
	}})
	for _, key := range []string{"authorization", auth.DelegationMetadataKey} {
		for _, values := range [][]string{{""}, {"Bearer test-token"}, {"", "another"}} {
			if _, err := svids.ResolveSubject(metadata.NewIncomingContext(ctx, metadata.MD{key: values})); status.Code(err) != codes.Unauthenticated {
				t.Errorf("metadata %s=%q: %v", key, values, err)
			}
		}
	}
	if got, err := svids.ResolveSubject(ctx); err != nil || got != workload.Subject {
		t.Fatalf("direct subject = %#v, %v; want %#v", got, err, workload.Subject)
	}
	workload.Revoke(t)
	if _, err := svids.ResolveSubject(ctx); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("revoked direct subject: %v", err)
	}
}

type peerResolverFunc func(context.Context, *x509.Certificate) (resolver.Peer, error)

func (f peerResolverFunc) Resolve(ctx context.Context, leaf *x509.Certificate) (resolver.Peer, error) {
	return f(ctx, leaf)
}

func TestSVIDReceiverPreservesProvenanceAndRefusesWithoutAnotherReader(t *testing.T) {
	policy, workload, _ := svidWorkload(t)
	issued := transporttesting.NewCA(t).Issue(t, workload.URI)
	pair, err := tls.LoadX509KeyPair(issued.CertFile, issued.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	ctx := peer.NewContext(t.Context(), &peer.Peer{AuthInfo: credentials.TLSInfo{
		State: tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}},
	}})
	namespaces := []string{workload.Record.Namespace}
	identities := policy.View()
	direct, err := auth.NewSVIDResolver(workload.Objects, namespaces, identities)
	if err != nil {
		t.Fatal(err)
	}
	records, err := resolver.New(workload.Objects, namespaces, identities)
	if err != nil {
		t.Fatal(err)
	}
	var lookupError error
	selected, err := auth.NewSVIDResolverWithRecords(peerResolverFunc(func(ctx context.Context, leaf *x509.Certificate) (resolver.Peer, error) {
		if lookupError != nil {
			return resolver.Peer{}, lookupError
		}
		return records.Resolve(ctx, leaf)
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, receiver := range []*auth.SVIDResolver{direct, selected} {
		if got, err := receiver.ResolveSubject(ctx); err != nil || got != workload.Subject {
			t.Fatalf("receiver proof = %#v, %v; want %#v", got, err, workload.Subject)
		}
	}
	lookupError = resolver.ErrUnavailable
	if got, err := selected.ResolveSubject(ctx); got != nil || status.Code(err) != codes.Unavailable {
		t.Fatalf("selected reader unavailable = %#v, %v; want UNAVAILABLE", got, err)
	}
	lookupError = nil
	workload.Issue(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	for _, receiver := range []*auth.SVIDResolver{direct, selected} {
		if got, err := receiver.ResolveSubject(ctx); got != nil || status.Code(err) != codes.Unauthenticated {
			t.Fatalf("replaced credential = %#v, %v; want UNAUTHENTICATED", got, err)
		}
	}
}
