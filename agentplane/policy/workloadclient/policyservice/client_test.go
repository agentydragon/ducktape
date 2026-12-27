package policyservice

import (
	"context"
	"crypto/x509"
	"errors"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type lookupFunc func(context.Context, *policypb.ResolveWorkloadCredentialRequest, ...grpc.CallOption) (*policypb.ResolveWorkloadCredentialResponse, error)

func (f lookupFunc) ResolveWorkloadCredential(ctx context.Context, req *policypb.ResolveWorkloadCredentialRequest, opts ...grpc.CallOption) (*policypb.ResolveWorkloadCredentialResponse, error) {
	return f(ctx, req, opts...)
}

const testURI = "spiffe://agentplane/test-sandboxes/test-runner/00000000000000000000000000000001"

func testLeaf(t *testing.T) *x509.Certificate {
	t.Helper()
	uri, err := url.Parse(testURI)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	return &x509.Certificate{
		URIs: []*url.URL{uri}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
	}
}

func TestReceiverChecksTheCertificateBeforeLookup(t *testing.T) {
	for name, invalidate := range map[string]func(*x509.Certificate){
		"expired":     func(leaf *x509.Certificate) { leaf.NotAfter = time.Now().Add(-time.Second) },
		"server only": func(leaf *x509.Certificate) { leaf.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth} },
		"other namespace": func(leaf *x509.Certificate) {
			leaf.URIs[0].Path = "/unserved/test-runner/00000000000000000000000000000001"
		},
		"service URI":    func(leaf *x509.Certificate) { leaf.URIs[0].Path = "/sessions" },
		"foreign domain": func(leaf *x509.Certificate) { leaf.URIs[0].Host = "another-domain" },
	} {
		t.Run(name, func(t *testing.T) {
			selected, err := Records(lookupFunc(func(context.Context, *policypb.ResolveWorkloadCredentialRequest, ...grpc.CallOption) (*policypb.ResolveWorkloadCredentialResponse, error) {
				t.Fatal("invalid certificate reached PolicyService")
				return nil, nil
			}), []string{"test-sandboxes"})
			if err != nil {
				t.Fatal(err)
			}
			leaf := testLeaf(t)
			invalidate(leaf)
			if _, err := selected.Resolve(t.Context(), leaf); !errors.Is(err, resolver.ErrRefused) {
				t.Fatalf("resolve = %v, want refusal", err)
			}
		})
	}
}

func TestPolicyServiceLookupKeepsProofAndFailsClosed(t *testing.T) {
	proof := &policypb.ResolveWorkloadCredentialResponse{
		Identity: &policypb.PolicyResourceIdentity{Namespace: "test-policy", Name: "test-identity", Uid: "identity-uid"},
		Owner: &kubernetespb.OwnerReference{
			ApiVersion: "agentplane.allegedly.works/v1alpha1", Kind: "Sandbox", Name: "test-runner",
			Uid: "sandbox-uid", Controller: true,
		},
		AcceptedBinding: &policypb.ResolveWorkloadCredentialResponse_VmiUid{VmiUid: "vmi-uid"},
		Pod:             &policypb.ResolvedWorkloadPod{Name: "test-launcher", Uid: "pod-uid"},
	}
	var lookupError error
	var requests int
	selected, err := Records(lookupFunc(func(_ context.Context, req *policypb.ResolveWorkloadCredentialRequest, _ ...grpc.CallOption) (*policypb.ResolveWorkloadCredentialResponse, error) {
		requests++
		if req.GetUri() != testURI {
			t.Errorf("lookup URI = %q, want %q", req.GetUri(), testURI)
		}
		return proof, lookupError
	}), []string{"test-sandboxes"})
	if err != nil {
		t.Fatal(err)
	}
	leaf := testLeaf(t)
	peer, err := selected.Resolve(t.Context(), leaf)
	if err != nil {
		t.Fatal(err)
	}
	uri, _ := peer.Workload.URI()
	if uri != testURI || peer.Subject.Name != "test-identity" || peer.Subject.UID != "identity-uid" ||
		peer.Environment == nil || peer.Environment.Name != "test-runner" || peer.Environment.UID != "sandbox-uid" ||
		peer.Binding != (registration.VMIIncarnation{UID: "vmi-uid"}) ||
		peer.Pod == nil || peer.Pod.UID != "pod-uid" || peer.Pod.Name != "test-launcher" {
		t.Fatalf("resolved incomplete or incorrect proof: %+v", peer)
	}
	for code, want := range map[codes.Code]error{
		codes.NotFound: resolver.ErrRefused, codes.Unavailable: resolver.ErrUnavailable,
		codes.InvalidArgument:  resolver.ErrRefused,
		codes.PermissionDenied: resolver.ErrUnavailable, codes.Unimplemented: resolver.ErrUnavailable,
	} {
		lookupError = status.Error(code, "test lookup failure")
		peer, err := selected.Resolve(t.Context(), leaf)
		if !errors.Is(err, want) || !reflect.DeepEqual(peer, resolver.Peer{}) {
			t.Errorf("lookup %s resolved %+v, %v, want %v without proof", code, peer, err, want)
		}
	}
	if requests != 6 {
		t.Fatalf("lookup called %d times, want 6", requests)
	}
}

func TestIncompletePositiveLookupCannotAuthorizeAWorkload(t *testing.T) {
	identity := &policypb.PolicyResourceIdentity{Namespace: "test-policy", Name: "test-identity", Uid: "identity-uid"}
	for name, proof := range map[string]*policypb.ResolveWorkloadCredentialResponse{
		"no proof":      nil,
		"no Identity":   {},
		"empty binding": {Identity: identity, AcceptedBinding: &policypb.ResolveWorkloadCredentialResponse_PodUid{}},
		"owner without binding": {
			Identity: identity,
			Owner:    &kubernetespb.OwnerReference{ApiVersion: "example.test/v1", Kind: "Sandbox", Name: "test", Uid: "owner", Controller: true},
		},
		"mismatched Pod": {
			Identity:        identity,
			AcceptedBinding: &policypb.ResolveWorkloadCredentialResponse_PodUid{PodUid: "bound-pod"},
			Pod:             &policypb.ResolvedWorkloadPod{Name: "test-pod", Uid: "different-pod"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			selected, err := Records(lookupFunc(func(context.Context, *policypb.ResolveWorkloadCredentialRequest, ...grpc.CallOption) (*policypb.ResolveWorkloadCredentialResponse, error) {
				return proof, nil
			}), []string{"test-sandboxes"})
			if err != nil {
				t.Fatal(err)
			}
			if peer, err := selected.Resolve(t.Context(), testLeaf(t)); !errors.Is(err, resolver.ErrUnavailable) || !reflect.DeepEqual(peer, resolver.Peer{}) {
				t.Fatalf("lookup returned malformed proof but resolved %+v, %v", peer, err)
			}
		})
	}
}

func TestExactProof(t *testing.T) {
	id, err := workloadid.Parse(testURI)
	if err != nil {
		t.Fatal(err)
	}
	proof := &policypb.ResolveWorkloadCredentialResponse{
		Subject:         &identitypb.Identity{Name: "subject", Uid: "identity-uid"},
		Environment:     &resourcepb.SandboxTarget{Name: "sandbox", Uid: "environment-uid"},
		AcceptedBinding: &policypb.ResolveWorkloadCredentialResponse_PodUid{PodUid: "pod-uid"},
	}
	peer, err := resolvedPeer(id, proof)
	if err != nil || peer.Subject.UID != "identity-uid" || peer.Environment == nil || peer.Environment.UID != "environment-uid" {
		t.Fatalf("exact proof = %+v, %v", peer, err)
	}
	for name, mutate := range map[string]func(*policypb.ResolveWorkloadCredentialResponse){
		"mixed identity": func(p *policypb.ResolveWorkloadCredentialResponse) {
			p.Identity = &policypb.PolicyResourceIdentity{Namespace: "other"}
		},
		"mixed owner": func(p *policypb.ResolveWorkloadCredentialResponse) {
			p.Owner = &kubernetespb.OwnerReference{Uid: "other"}
		},
		"unbound":         func(p *policypb.ResolveWorkloadCredentialResponse) { p.AcceptedBinding = nil },
		"missing UID":     func(p *policypb.ResolveWorkloadCredentialResponse) { p.Environment.Uid = "" },
		"missing subject": func(p *policypb.ResolveWorkloadCredentialResponse) { p.Subject = nil },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := proto.CloneOf(proof)
			mutate(invalid)
			if _, err := resolvedPeer(id, invalid); !errors.Is(err, resolver.ErrUnavailable) {
				t.Fatalf("malformed proof = %v", err)
			}
		})
	}
}

func TestUIDProofDoesNotCombineWithProvisioningDetails(t *testing.T) {
	id, err := workloadid.Parse(testURI)
	if err != nil {
		t.Fatal(err)
	}
	proof := &policypb.ResolveWorkloadCredentialResponse{IdentityUid: "caller", EnvironmentUid: new("env")}
	peer, err := resolvedPeer(id, proof)
	if err != nil || peer.Subject.UID != "caller" || peer.Environment == nil || peer.Environment.UID != "env" || peer.Binding != nil || peer.Pod != nil {
		t.Fatalf("UID proof: %+v, %v", peer, err)
	}
	proof.AcceptedBinding = &policypb.ResolveWorkloadCredentialResponse_PodUid{PodUid: "pod"}
	if _, err := resolvedPeer(id, proof); !errors.Is(err, resolver.ErrUnavailable) {
		t.Fatalf("mixed proofs: %v", err)
	}
	proof.AcceptedBinding = nil
	proof.IdentityUid = ""
	if _, err := resolvedPeer(id, proof); !errors.Is(err, resolver.ErrUnavailable) {
		t.Fatalf("Environment without Identity: %v", err)
	}
}
