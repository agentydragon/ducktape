package informer

import (
	"context"
	"errors"
	"net/http"
	"path"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/policytest"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/testing/httptransport"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"k8s.io/client-go/rest"
)

func TestIndexFollowsTheAPIServer(t *testing.T) {
	f := newFixture(t)
	secret := f.secret(f.credentials, "test-secret", "first-value")
	f.Create(secret)
	// Only the credentials namespace is read, and the index keys a Secret by name alone.
	f.Create(f.secret(f.elsewhere, "test-elsewhere", "other-namespace-value"))
	manager := f.policy.Manager()
	create := func(name, secret string) *policypb.EgressCredential {
		response, err := manager.CreateEgressCredential(t.Context(), &policypb.CreateEgressCredentialRequest{Name: name, Spec: credentialSpec(secret)})
		if err != nil {
			t.Fatal(err)
		}
		return response.GetRecord()
	}
	credential := create("test-cred", "test-secret")
	other := create("test-cred-elsewhere", "test-elsewhere")
	f.policy.SeedDatabasePolicySet(t, "test-egress", &resourcepb.PolicySetSpec{
		Grants: []*resourcepb.Grant{egressRule(credential.Identity.Uid), egressRule(other.Identity.Uid)},
	})
	set := f.policy.DatabasePolicySet(t, "test-egress")
	agent := f.policy.CreateIdentityAndWait(t, "test-workload")
	subject := reader.Identity{UID: agent.UID}
	f.policy.SeedDatabasePolicyBinding(t, "test-grant", &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: agent.UID}}},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: string(set.GetIdentity().GetUid())}},
	})
	f.start()

	allowed := func(substitution string) policy.Decision {
		result := policy.Allowed{Binding: "test-grant", Policy: "test-egress", Rule: 0}
		if substitution != "" {
			result.Credential = "test-cred"
			result.CredentialUID = credential.GetIdentity().GetUid()
			result.Rewrites = substituted(substitution)
		}
		return result
	}

	f.eventually("the index to sync", f.index.Health.Available)
	f.eventuallyDecides(subject, "test-cred", allowed("first-value"))
	f.eventuallyDecides(subject, "test-cred-elsewhere", policy.Denied{Reason: decision.CredentialUnavailable})

	secret.Data["token"] = []byte("second-value")
	f.Update(secret)
	f.eventuallyDecides(subject, "test-cred", allowed("second-value"))

	if _, err := manager.DeleteEgressCredential(t.Context(), &policypb.DeleteEgressCredentialRequest{Name: "test-cred", RecordUid: credential.GetIdentity().GetUid()}); err != nil {
		t.Fatal(err)
	}
	f.eventuallyDecides(subject, "test-cred", policy.Denied{Reason: decision.CredentialUnavailable})

	f.policy.DeleteDatabasePolicyBinding(t, "test-grant")
	f.eventuallyDecides(subject, "test-cred", policy.Denied{Reason: decision.NoBinding})
}

// Credentials and Secrets are watched beside the rules, through clients that record their health: a
// kind whose requests fail keeps the index unavailable and is named as failing.
func TestAFailingKindKeepsTheIndexUnavailable(t *testing.T) {
	for _, kind := range []watchhealth.Kind{policy.Secrets} {
		t.Run(string(kind), func(t *testing.T) {
			f := newFixture(t)
			base := rest.CopyConfig(apiConfig)
			base.Wrap(func(next http.RoundTripper) http.RoundTripper {
				return httptransport.RoundTripperFunc(func(request *http.Request) (*http.Response, error) {
					if watchhealth.Kind(path.Base(request.URL.Path)) == kind {
						return nil, errors.New("test fault: the API server is unreachable")
					}
					return next.RoundTrip(request)
				})
			})
			f.startThrough(base)
			f.eventually(string(kind)+" to be reported failing", func() bool {
				_, failing := f.index.Health.Status().Failing[kind]
				return failing
			})
			if f.index.Health.Available() {
				t.Errorf("the index is available while %s fails", kind)
			}
		})
	}
}

// A malformed definition from a buggy publisher invalidates the last good copy.
func TestACredentialThatDoesNotParseIsRemoved(t *testing.T) {
	index := policy.NewIndex()
	subject := reader.Identity{UID: "test-workload-uid"}
	index.Rules.PutIdentity(subject.UID)
	set := policytest.Set("", "test-egress", &resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{host}, CredentialRef: &resourcepb.CredentialRef{Uid: "test-uid"}}}})
	index.Rules.PutPolicySet(set)
	index.Rules.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-grant"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: subject.UID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: string(set.GetIdentity().GetUid())}},
		},
	})
	index.PutSecret(resources.NewSecret("test-secret", map[string]string{"token": "test-value"}))
	informer := &Informer{index: index}

	credential := &policypb.EgressCredential{
		Identity: &policypb.PolicyResourceIdentity{Namespace: "test-rules", Name: "test-cred", Uid: "test-uid"},
		Spec:     credentialSpec("test-secret"),
	}
	informer.putCredential(credential)
	if got, want := decide(index, subject, "test-cred"), (policy.Allowed{
		Binding: "test-grant", Policy: "test-egress", Credential: "test-cred",
		CredentialUID: credential.GetIdentity().GetUid(), Rewrites: substituted("test-value"),
	}); !reflect.DeepEqual(got, want) {
		t.Fatalf("decision = %#v, want %#v", got, want)
	}

	credential.Spec.Targets = nil
	informer.putCredential(credential)
	if got, want := decide(index, subject, "test-cred"), (policy.Denied{Reason: decision.CredentialUnavailable}); !reflect.DeepEqual(got, want) {
		t.Errorf("decision = %#v, want %#v", got, want)
	}
}

type blockedCredentialWatch struct {
	policypb.PolicyServiceClient
	blocked atomic.Bool
}

func (p *blockedCredentialWatch) WatchEgressCredentials(ctx context.Context, request *policypb.WatchEgressCredentialsRequest, opts ...grpc.CallOption) (grpc.ServerStreamingClient[policypb.WatchEgressCredentialsResponse], error) {
	if p.blocked.Load() {
		return nil, status.Error(codes.Unavailable, "test credential definition outage")
	}
	return p.PolicyServiceClient.WatchEgressCredentials(ctx, request, opts...)
}

func TestCredentialWatchFailureKeepsIndexUnavailableAndRecovers(t *testing.T) {
	f := newFixture(t)
	service := &blockedCredentialWatch{PolicyServiceClient: f.policy.Policy()}
	service.blocked.Store(true)
	f.index = policy.NewIndex()
	observer, err := New(apiConfig, Config{
		Index: f.index, RulesNamespace: f.rules, CredentialsNamespace: f.credentials,
		Identities: f.policy.View(), PolicyService: service,
	})
	if err != nil {
		t.Fatal(err)
	}
	kubeapiserver.RunUntilCleanup(t, observer.Run)
	f.eventually("credential watch failure", func() bool {
		state := f.index.Health.Status()
		_, failed := state.Failing[policy.Credentials]
		return failed && !state.Available
	})
	service.blocked.Store(false)
	f.eventually("policy and credential snapshot to sync", f.index.Health.Available)
}
