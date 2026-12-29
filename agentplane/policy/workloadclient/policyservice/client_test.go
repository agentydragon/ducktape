package policyservice

import (
	"context"
	"crypto/x509"
	"errors"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type lookupFunc func(context.Context, *policypb.ResolveWorkloadCredentialRequest, ...grpc.CallOption) (*policypb.ResolveWorkloadCredentialResponse, error)

func (f lookupFunc) ResolveWorkloadCredential(ctx context.Context, req *policypb.ResolveWorkloadCredentialRequest, opts ...grpc.CallOption) (*policypb.ResolveWorkloadCredentialResponse, error) {
	return f(ctx, req, opts...)
}

const testURI = "spiffe://agentplane/test-environments/test-runner/00000000000000000000000000000001"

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
			}), []string{"test-environments"})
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
	proof := &policypb.ResolveWorkloadCredentialResponse{IdentityUid: "identity-uid", EnvironmentUid: new("environment-uid")}
	var lookupError error
	var requests int
	selected, err := Records(lookupFunc(func(_ context.Context, req *policypb.ResolveWorkloadCredentialRequest, _ ...grpc.CallOption) (*policypb.ResolveWorkloadCredentialResponse, error) {
		requests++
		if req.GetUri() != testURI {
			t.Errorf("lookup URI = %q, want %q", req.GetUri(), testURI)
		}
		return proof, lookupError
	}), []string{"test-environments"})
	if err != nil {
		t.Fatal(err)
	}
	leaf := testLeaf(t)
	peer, err := selected.Resolve(t.Context(), leaf)
	if err != nil {
		t.Fatal(err)
	}
	uri, _ := peer.Workload.URI()
	if uri != testURI || peer.Subject.UID != "identity-uid" || peer.Environment == nil || peer.Environment.UID != "environment-uid" || peer.Binding != nil || peer.Pod != nil {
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
	id, err := workloadid.Parse(testURI)
	if err != nil {
		t.Fatal(err)
	}
	for _, proof := range []*policypb.ResolveWorkloadCredentialResponse{nil, {}, {EnvironmentUid: new("env")}, {IdentityUid: "caller", EnvironmentUid: new("")}} {
		if _, err := resolvedPeer(id, proof); !errors.Is(err, resolver.ErrUnavailable) {
			t.Fatalf("malformed proof %v: %v", proof, err)
		}
	}
	peer, err := resolvedPeer(id, &policypb.ResolveWorkloadCredentialResponse{IdentityUid: "standing"})
	if err != nil || peer.Environment != nil || peer.Subject.UID != "standing" {
		t.Fatalf("standing workload: %+v %v", peer, err)
	}
}
