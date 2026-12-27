package resolver_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/testing/memoryrecords"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"k8s.io/apimachinery/pkg/types"
)

const (
	servedNamespace   = "test-workloads"
	unservedNamespace = "test-elsewhere"
	policyNamespace   = "test-policies"
	subjectIdentity   = "test-agent-identity"
)

// stored holds the records the resolver reads. The resolver only reads them, so an in-memory store stands in for
// PolicyService's, including records PolicyService would refuse to hold.
var stored = memoryrecords.New()

func TestMain(m *testing.M) { os.Exit(policyservice.RunTests(m.Run)) }

// The Sandbox a record names as its holder is data: no Sandbox exists here, and the resolver never
// looks for one.
func environmentHolder(name string) registration.Holder {
	return registration.Environment{Name: name, UID: "0f0e0d0c-0b0a-4908-8706-050403020100"}
}

var (
	// boxHolder holds an ownerless bound record, as an Identity's sandbox box's is.
	boxHolder      = registration.ActionBox{Caller: registration.Identity{Name: "test-caller", UID: "test-caller-uid"}}
	standingHolder = registration.Standing{DeclarationUID: "test-declaration-uid"}
)

func podBinding(uid types.UID) registration.Pod { return registration.Pod{Name: "test-pod", UID: uid} }

var credentialIDs = []string{"0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"}

type issued struct {
	record registration.Registration
	uri    string
	leaf   *x509.Certificate
}

func issuedOf(t *testing.T, ca *transporttesting.CA, record registration.Registration) issued {
	t.Helper()
	uri, err := record.URI()
	if err != nil {
		t.Fatal(err)
	}
	return issued{record: record, uri: uri, leaf: leafFor(t, ca, uri, x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth)}
}

// issue stores a record and the status the issuer would report for credential id accepted for accepted, and a leaf
// for its URI.
func issue(t *testing.T, ca *transporttesting.CA, namespace, name string, holder registration.Holder, subject registration.Identity, binding registration.Binding, accepted registration.Incarnation, id string) issued {
	t.Helper()
	ctx := t.Context()
	if err := stored.Create(ctx, registration.Registration{Namespace: namespace, Name: name, Holder: holder, Subject: subject, Binding: binding}); err != nil {
		t.Fatal(err)
	}
	record, err := stored.Get(ctx, namespace, name)
	if err != nil {
		t.Fatal(err)
	}
	status := registration.Status{ObservedGeneration: record.Generation, CredentialID: id, SecretName: "svid-" + name + "-" + id, Accepted: accepted}
	if err := stored.Report(ctx, record, status); err != nil {
		t.Fatal(err)
	}
	if record, err = stored.Get(ctx, namespace, name); err != nil {
		t.Fatal(err)
	}
	return issuedOf(t, ca, record)
}

func leafFor(t *testing.T, ca *transporttesting.CA, uri string, usages ...x509.ExtKeyUsage) *x509.Certificate {
	t.Helper()
	config := ca.IssueWithUsage(t, uri, usages...)
	pair, err := tls.LoadX509KeyPair(config.CertFile, config.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

// testWorld is one test's PolicyService, on its own PostgreSQL clone, with the test's subject Identity.
type testWorld struct {
	policy   *policyservice.Fixture
	identity auth.Identity
}

func newWorld(t *testing.T) testWorld {
	t.Helper()
	policy := policyservice.New(t, policyNamespace, peertls.SessionsURI)
	return testWorld{policy: policy, identity: policy.CreateIdentityAndWait(t, subjectIdentity)}
}

func (w testWorld) uid() types.UID { return types.UID(w.identity.UID) }

func (w testWorld) subject() registration.Identity {
	return registration.Identity{Name: subjectIdentity, UID: w.uid()}
}

func (w testWorld) resolver(t *testing.T, records resolver.Records) *resolver.Resolver {
	t.Helper()
	return newResolverWithIdentities(t, records, w.policy.View())
}

func newResolverWithIdentities(t *testing.T, records resolver.Records, identities auth.IdentityUIDReader) *resolver.Resolver {
	t.Helper()
	resolves, err := resolver.New(records, []string{servedNamespace}, identities)
	if err != nil {
		t.Fatal(err)
	}
	return resolves
}

func requireRefused(t *testing.T, resolves *resolver.Resolver, leaf *x509.Certificate) {
	t.Helper()
	if peer, err := resolves.Resolve(t.Context(), leaf); !errors.Is(err, resolver.ErrRefused) {
		t.Fatalf("resolved %+v, %v; want refused", peer, err)
	}
}

func TestSubjectLabelComesFromThePinnedUID(t *testing.T) {
	world := newWorld(t)
	subject := world.subject()
	subject.Name = "former-name"
	world.policy.CreateIdentityAndWait(t, subject.Name)
	issued := issue(t, transporttesting.NewCA(t), servedNamespace, "test-renamed", standingHolder, subject, nil, nil, credentialIDs[0])
	peer, err := world.resolver(t, stored).Resolve(t.Context(), issued.leaf)
	if err != nil || peer.Subject != world.subject() {
		t.Fatalf("old label resolved to %+v, %v; want %+v", peer.Subject, err, world.subject())
	}
}

func TestAnAcceptedIncarnationResolvesToItsIdentity(t *testing.T) {
	ca := transporttesting.NewCA(t)
	pod := types.UID("11111111-1111-4111-8111-111111111111")
	world := newWorld(t)
	owned := issue(t, ca, servedNamespace, "test-accepted", environmentHolder("test-accepted"), world.subject(), podBinding(pod), registration.PodIncarnation{UID: pod}, credentialIDs[0])
	peer, err := world.resolver(t, stored).Resolve(t.Context(), owned.leaf)
	if err != nil {
		t.Fatal(err)
	}
	if peer.Subject != world.subject() || peer.Binding != (registration.PodIncarnation{UID: pod}) || peer.Pod == nil || *peer.Pod != podBinding(pod) ||
		peer.Environment == nil || *peer.Environment != owned.record.Holder ||
		peer.Workload != (workloadid.ID{Namespace: servedNamespace, Name: "test-accepted", CredentialID: credentialIDs[0]}) {
		t.Fatalf("resolved %+v", peer)
	}
}

// Deleting an Identity revokes every credential naming it, and a same-named successor is another
// incarnation. The record is ownerless and bound, as an Identity's sandbox box's is: nothing owns
// it, so the Identity's deletion revokes it without deleting it.
func TestADeletedIdentityRevokesItsCredentials(t *testing.T) {
	ctx := t.Context()
	ca := transporttesting.NewCA(t)
	pod := types.UID("13131313-1313-4131-8131-131313131313")
	policy := newWorld(t).policy
	identity := policy.CreateIdentityAndWait(t, "test-deleted-identity")
	subject := registration.Identity{Name: identity.Name, UID: types.UID(identity.UID)}
	record := issue(t, ca, servedNamespace, "test-deleted-identity", boxHolder, subject, podBinding(pod), registration.PodIncarnation{UID: pod}, credentialIDs[0])
	resolves := newResolverWithIdentities(t, stored, policy.View())
	if _, err := resolves.Resolve(ctx, record.leaf); err != nil {
		t.Fatal(err)
	}
	policy.DeleteIdentityAndWait(t, identity)
	requireRefused(t, resolves, record.leaf)
	policy.CreateIdentityAndWait(t, identity.Name)
	requireRefused(t, resolves, record.leaf)
}

// A registration without an Identity UID is refused, including after a same-name replacement.
func TestARecordWithoutIdentityUIDIsRefused(t *testing.T) {
	ca := transporttesting.NewCA(t)
	world := newWorld(t)
	policy := world.policy
	identity := policy.CreateIdentityAndWait(t, "test-standing-identity")
	standing := issue(t, ca, servedNamespace, "test-standing-identity", standingHolder, registration.Identity{Name: identity.Name}, nil, nil, credentialIDs[0])
	resolves := newResolverWithIdentities(t, stored, policy.View())
	requireRefused(t, resolves, standing.leaf)
	policy.DeleteIdentityAndWait(t, identity)
	requireRefused(t, resolves, standing.leaf)
	policy.CreateIdentityAndWait(t, identity.Name)
	requireRefused(t, resolves, standing.leaf)
	pod := types.UID("14141414-1414-4141-8141-141414141414")
	bound := issue(t, ca, servedNamespace, "test-bound-unpinned-identity", boxHolder, registration.Identity{Name: subjectIdentity},
		podBinding(pod), registration.PodIncarnation{UID: pod}, credentialIDs[1])
	requireRefused(t, resolves, bound.leaf)
}

// A standing workload has no owner and no binding; its record alone is its incarnation.
func TestAStandingWorkloadNeedsNoBinding(t *testing.T) {
	ca := transporttesting.NewCA(t)
	world := newWorld(t)
	standing := issue(t, ca, servedNamespace, "test-standing", standingHolder, world.subject(), nil, nil, credentialIDs[0])
	peer, err := world.resolver(t, stored).Resolve(t.Context(), standing.leaf)
	if err != nil || peer.Binding != nil || peer.Pod != nil || peer.Environment != nil || peer.Subject != world.subject() {
		t.Fatalf("resolved %+v, %v", peer, err)
	}
}

func TestRefusals(t *testing.T) {
	ca := transporttesting.NewCA(t)
	pod := types.UID("22222222-2222-4222-8222-222222222222")
	other := types.UID("33333333-3333-4333-8333-333333333333")
	accepted := registration.PodIncarnation{UID: pod}
	world := newWorld(t)
	resolves := world.resolver(t, stored)
	// An Identity of the same name in another PolicyService has another UID.
	foreign := newWorld(t)
	owned := func(name string, subject registration.Identity, binding registration.Binding, accepted registration.Incarnation, id string) issued {
		return issue(t, ca, servedNamespace, name, environmentHolder(name), subject, binding, accepted, id)
	}

	for name, leaf := range map[string]func(t *testing.T) *x509.Certificate{
		"the Sandbox URI form": func(t *testing.T) *x509.Certificate {
			return leafFor(t, ca, "spiffe://agentplane/environment-runtime/"+servedNamespace+"/"+string(pod)+"/"+credentialIDs[0], x509.ExtKeyUsageClientAuth)
		},
		"a server-only certificate": func(t *testing.T) *x509.Certificate {
			return leafFor(t, ca, owned("test-server-only", world.subject(), podBinding(pod), accepted, credentialIDs[0]).uri, x509.ExtKeyUsageServerAuth)
		},
		"an expired certificate": func(t *testing.T) *x509.Certificate {
			record := owned("test-expired", world.subject(), podBinding(pod), accepted, credentialIDs[0])
			config := ca.IssueWithValidity(t, record.uri, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour), x509.ExtKeyUsageClientAuth)
			pair, err := tls.LoadX509KeyPair(config.CertFile, config.KeyFile)
			if err != nil {
				t.Fatal(err)
			}
			leaf, err := x509.ParseCertificate(pair.Certificate[0])
			if err != nil {
				t.Fatal(err)
			}
			return leaf
		},
		"a namespace the verifier does not serve": func(t *testing.T) *x509.Certificate {
			return issue(t, ca, unservedNamespace, "test-unserved", environmentHolder("test-unserved"), world.subject(), podBinding(pod), accepted, credentialIDs[0]).leaf
		},
		"no record": func(t *testing.T) *x509.Certificate {
			uri, err := workloadid.ID{Namespace: servedNamespace, Name: "test-missing", CredentialID: credentialIDs[0]}.URI()
			if err != nil {
				t.Fatal(err)
			}
			return leafFor(t, ca, uri, x509.ExtKeyUsageClientAuth)
		},
		"a rotated credential ID": func(t *testing.T) *x509.Certificate {
			record := owned("test-rotated", world.subject(), podBinding(pod), accepted, credentialIDs[1])
			uri, err := workloadid.ID{Namespace: servedNamespace, Name: record.record.Name, CredentialID: credentialIDs[0]}.URI()
			if err != nil {
				t.Fatal(err)
			}
			return leafFor(t, ca, uri, x509.ExtKeyUsageClientAuth)
		},
		"an owned record with no accepted binding": func(t *testing.T) *x509.Certificate {
			return owned("test-unaccepted", world.subject(), podBinding(pod), nil, credentialIDs[0]).leaf
		},
		"an owned record before its incarnation exists": func(t *testing.T) *x509.Certificate {
			return owned("test-unbound", world.subject(), nil, nil, credentialIDs[0]).leaf
		},
		"a binding the owner cleared": func(t *testing.T) *x509.Certificate {
			return owned("test-cleared", world.subject(), nil, accepted, credentialIDs[0]).leaf
		},
		"a binding the owner replaced": func(t *testing.T) *x509.Certificate {
			return owned("test-replaced", world.subject(), podBinding(other), accepted, credentialIDs[0]).leaf
		},
		"an ownerless record with a binding but no acceptance": func(t *testing.T) *x509.Certificate {
			return issue(t, ca, servedNamespace, "test-ownerless", boxHolder, world.subject(), podBinding(pod), nil, credentialIDs[0]).leaf
		},
		"an Identity subject with another UID": func(t *testing.T) *x509.Certificate {
			return owned("test-identity-uid", registration.Identity{Name: subjectIdentity, UID: other}, podBinding(pod), accepted, credentialIDs[0]).leaf
		},
		"an Identity subject naming another PolicyService's Identity of the same name": func(t *testing.T) *x509.Certificate {
			return owned("test-identity-local", foreign.subject(), podBinding(pod), accepted, credentialIDs[0]).leaf
		},
		"an Identity subject that does not exist": func(t *testing.T) *x509.Certificate {
			return owned("test-identity-missing", registration.Identity{Name: "test-missing-identity", UID: other}, podBinding(pod), accepted, credentialIDs[0]).leaf
		},
	} {
		t.Run(name, func(t *testing.T) { requireRefused(t, resolves, leaf(t)) })
	}
}

// A name a later owner reuses gets a new record and a fresh ID; the earlier incarnation's
// certificate names the same record but not its ID.
func TestAStaleCredentialIsRefusedAfterNameReuse(t *testing.T) {
	ca := transporttesting.NewCA(t)
	pod := types.UID("44444444-4444-4444-8444-444444444444")
	accepted := registration.PodIncarnation{UID: pod}
	world := newWorld(t)
	first := issue(t, ca, servedNamespace, "test-reused", environmentHolder("test-reused"), world.subject(), podBinding(pod), accepted, credentialIDs[0])
	resolves := world.resolver(t, stored)
	if _, err := resolves.Resolve(t.Context(), first.leaf); err != nil {
		t.Fatal(err)
	}
	if err := stored.Revoke(t.Context(), first.record); err != nil {
		t.Fatal(err)
	}
	requireRefused(t, resolves, first.leaf)
	second := issue(t, ca, servedNamespace, "test-reused", environmentHolder("test-reused"), world.subject(), podBinding(pod), accepted, credentialIDs[1])
	requireRefused(t, resolves, first.leaf)
	if _, err := resolves.Resolve(t.Context(), second.leaf); err != nil {
		t.Fatal(err)
	}
}

// failingRecords is a registration store whose reads fail.
type failingRecords struct{}

func (failingRecords) GetByIssuedURI(context.Context, string) (registration.Registration, error) {
	return registration.Registration{}, errors.New("test registration store outage")
}

func TestAStoreErrorIsUnavailableNotRefused(t *testing.T) {
	ca := transporttesting.NewCA(t)
	pod := types.UID("66666666-6666-4666-8666-666666666666")
	world := newWorld(t)
	record := issue(t, ca, servedNamespace, "test-unavailable", environmentHolder("test-unavailable"), world.subject(), podBinding(pod), registration.PodIncarnation{UID: pod}, credentialIDs[0])
	if _, err := world.resolver(t, failingRecords{}).Resolve(t.Context(), record.leaf); !errors.Is(err, resolver.ErrUnavailable) {
		t.Fatalf("a store error resolved as %v", err)
	}
	identitiesFailing := failingIdentities{IdentityUIDReader: world.policy.View()}
	if _, err := newResolverWithIdentities(t, stored, identitiesFailing).Resolve(t.Context(), record.leaf); !errors.Is(err, resolver.ErrUnavailable) {
		t.Fatalf("an error reading the Identity resolved as %v", err)
	}
}

// failingIdentities is an Identity source whose lookups fail.
type failingIdentities struct{ auth.IdentityUIDReader }

func (failingIdentities) GetIdentityName(context.Context, string) (string, bool, error) {
	return "", false, errors.New("test PolicyService outage")
}

func TestNewRequiresAnIdentityReader(t *testing.T) {
	if _, err := resolver.New(stored, []string{servedNamespace}, nil); err == nil {
		t.Fatal("resolver accepted a missing Identity reader")
	}
}
