package identityclaims

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// stub is a PolicyService whose claim methods answer from fields set before a client calls.
type stub struct {
	policypb.UnimplementedPolicyServiceServer
	registerErr error
	gone        []*policypb.IdentityClaim
	opened      chan struct{}

	mu     sync.Mutex
	chunks []*policypb.SyncIdentityClaimsRequest
}

func (s *stub) RegisterIdentityClaim(context.Context, *policypb.RegisterIdentityClaimRequest) (*policypb.RegisterIdentityClaimResponse, error) {
	if s.registerErr != nil {
		return nil, s.registerErr
	}
	return &policypb.RegisterIdentityClaimResponse{}, nil
}

func (s *stub) SyncIdentityClaims(stream grpc.ClientStreamingServer[policypb.SyncIdentityClaimsRequest, policypb.SyncIdentityClaimsResponse]) error {
	close(s.opened)
	for {
		chunk, err := stream.Recv()
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.chunks = append(s.chunks, chunk)
		s.mu.Unlock()
		if chunk.GetLast() {
			return stream.SendAndClose(&policypb.SyncIdentityClaimsResponse{Gone: s.gone})
		}
	}
}

func (s *stub) received() []*policypb.SyncIdentityClaimsRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*policypb.SyncIdentityClaimsRequest(nil), s.chunks...)
}

func clientOf(t *testing.T, s *stub) *Client {
	t.Helper()
	target := grpcserver.ServeRegistered(t, func(server *grpc.Server) { policypb.RegisterPolicyServiceServer(server, s) })
	connection := grpcserver.NewClient(t, target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	return NewClient(policypb.NewPolicyServiceClient(connection))
}

var someIdentity = auth.Identity{Name: "agent", UID: "00000000-0000-0000-0000-000000000001"}

func TestSyncOpensStreamBeforeListing(t *testing.T) {
	s := &stub{opened: make(chan struct{})}
	client := clientOf(t, s)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// list waits for the server to have started the sync: it returns only if Sync opened the stream first.
	_, err := client.Sync(ctx, func(ctx context.Context) ([]Claim, error) {
		select {
		case <-s.opened:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSyncChunksEndsWithLastAndReturnsGone(t *testing.T) {
	s := &stub{opened: make(chan struct{}), gone: []*policypb.IdentityClaim{{IdentityUid: someIdentity.UID, ClaimKey: "k0"}}}
	client := clientOf(t, s)
	var claims []Claim
	for range 2*chunkSize + 1 {
		claims = append(claims, Claim{Identity: someIdentity, Key: "k"})
	}
	claims[0].Key = "k0"
	gone, err := client.Sync(t.Context(), func(context.Context) ([]Claim, error) { return claims, nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(gone) != 1 || gone[0] != (Claim{Identity: someIdentity, Key: "k0"}) {
		t.Fatalf("gone = %+v", gone)
	}
	chunks := s.received()
	var sizes []int
	for i, chunk := range chunks {
		sizes = append(sizes, len(chunk.GetClaims()))
		for _, claim := range chunk.GetClaims() {
			if claim.GetIdentityName() != "" || claim.GetIdentityUid() != someIdentity.UID {
				t.Fatalf("unexpected claim reference: %v", claim)
			}
		}
		if chunk.GetLast() != (i == len(chunks)-1) {
			t.Fatalf("chunk %d last = %v", i, chunk.GetLast())
		}
	}
	if len(sizes) != 3 || sizes[0] != chunkSize || sizes[1] != chunkSize || sizes[2] != 1 {
		t.Fatalf("chunk sizes = %v", sizes)
	}
}

func TestSyncEmptyListStillCompletes(t *testing.T) {
	s := &stub{opened: make(chan struct{})}
	if _, err := clientOf(t, s).Sync(t.Context(), func(context.Context) ([]Claim, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if chunks := s.received(); len(chunks) != 1 || !chunks[0].GetLast() {
		t.Fatalf("chunks = %+v, want one last chunk", chunks)
	}
}

func TestSyncListFailureSendsNoLastChunk(t *testing.T) {
	s := &stub{opened: make(chan struct{})}
	listFailure := errors.New("list failed")
	if _, err := clientOf(t, s).Sync(t.Context(), func(context.Context) ([]Claim, error) { return nil, listFailure }); !errors.Is(err, listFailure) {
		t.Fatalf("err = %v, want the list failure", err)
	}
	if chunks := s.received(); len(chunks) != 0 {
		t.Fatalf("chunks = %+v, want none: a stream without last changes nothing", chunks)
	}
}

func TestRegisterMapsStatuses(t *testing.T) {
	for name, tc := range map[string]struct {
		code codes.Code
		want error
	}{
		"NotFound is a dead incarnation":      {codes.NotFound, ErrIdentityGone},
		"FailedPrecondition is an OIDC login": {codes.FailedPrecondition, ErrLoginIdentity},
		"Unavailable fails closed":            {codes.Unavailable, ErrUnavailable},
		"DeadlineExceeded fails closed":       {codes.DeadlineExceeded, ErrUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			client := clientOf(t, &stub{registerErr: status.Error(tc.code, "refused")})
			if err := client.Register(t.Context(), someIdentity, "k"); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRegisterWithoutServerIsUnavailable(t *testing.T) {
	connection := grpcserver.NewClient(t, listenertest.RefusingAddress(t), grpc.WithTransportCredentials(insecure.NewCredentials()))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := NewClient(policypb.NewPolicyServiceClient(connection)).Register(ctx, someIdentity, "k"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}
