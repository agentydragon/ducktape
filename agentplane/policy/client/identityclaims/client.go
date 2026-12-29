// Package identityclaims is the one client through which an object owner (the Environment Controller, the Session
// Dispatcher, the MCP edge) claims the Identity incarnation its objects name, so that PolicyService refuses to
// delete the Identity while the object exists (agentplane/policy/SPEC.md, "Identity claims").
//
// The caller's SVID, on the connection the owner already uses for Identity lookups, decides the claim kind on the
// server; nothing here names it.
//
// Retry policy is the owner's: no method retries. An owner that must keep trying wraps the call itself and ends it
// with the context it passes, so a stuck PolicyService never holds more than that one caller.
package identityclaims

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	// ErrIdentityGone means no live Identity has the name and UID: the incarnation was deleted or never existed. The
	// owner must not commit an object that names it.
	ErrIdentityGone = errors.New("identity incarnation is gone")
	// ErrUnavailable means PolicyService could not be reached or did not answer before the caller's deadline. The
	// claim state is unknown: a bind must fail closed (be refused) rather than proceed without its claim.
	ErrUnavailable = errors.New("policy service unavailable")
)

// Claims is what an owner calls. Client is the implementation against PolicyService; testing.Fake is for tests.
type Claims interface {
	// Register claims identity for the object claimKey, idempotently. Owners register before they commit the
	// object naming the Identity, and Release if that commit fails. Errors wrap ErrIdentityGone when the
	// incarnation is dead and ErrUnavailable when the answer is unknown; a bind fails closed on any error.
	Register(ctx context.Context, identity auth.Identity, claimKey string) error
	// ClaimedUID reads an existing claim for this name and owner key, without creating one.
	ClaimedUID(ctx context.Context, name, claimKey string) (uid string, found bool, err error)
	// Release removes the claim, idempotently: an unknown claim and the claim of a deleted Identity succeed.
	// Owners release after the object naming the Identity is gone.
	Release(ctx context.Context, identityUID, claimKey string) error
	// Sync replaces the claims of this owner kind that are older than the sync with the ones list returns, and
	// returns the claims that name a dead incarnation: the owner treats those objects as naming a missing Identity.
	// The sync is opened before list runs, so a claim registered while list runs is never dropped; list is the
	// owner's current objects and must not be read before Sync is called.
	Sync(ctx context.Context, list func(ctx context.Context) ([]Claim, error)) ([]Claim, error)
}

// Claim is one claimed object: the Identity incarnation it names and the owner's key for the object (Environment
// `namespace/name/uid`, Session ID or Connection ID).
type Claim struct {
	Identity auth.Identity
	Key      string
}

// chunkSize is the claims per stream message, well below gRPC's default message limit.
const chunkSize = 500

// Client is Claims over a PolicyService connection.
type Client struct {
	policy policypb.PolicyServiceClient
}

// NewClient returns a Client over policy, the connection the owner already dials for Identity lookups.
func NewClient(policy policypb.PolicyServiceClient) *Client { return &Client{policy: policy} }

func (c *Client) Register(ctx context.Context, identity auth.Identity, claimKey string) error {
	_, err := c.policy.RegisterIdentityClaim(ctx, &policypb.RegisterIdentityClaimRequest{
		IdentityUid: identity.UID, ClaimKey: claimKey,
	})
	if status.Code(err) == codes.NotFound {
		return fmt.Errorf("register claim %q on Identity %+v: %w: %w", claimKey, identity, ErrIdentityGone, err)
	}
	if err != nil {
		return fmt.Errorf("register claim %q on Identity %+v: %w", claimKey, identity, classify(err))
	}
	return nil
}

func (c *Client) ClaimedUID(ctx context.Context, name, claimKey string) (string, bool, error) {
	response, err := c.policy.GetClaimedIdentity(ctx, &policypb.GetClaimedIdentityRequest{IdentityName: name, ClaimKey: claimKey})
	if status.Code(err) == codes.NotFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read claim %q: %w", claimKey, classify(err))
	}
	identity := response.GetIdentity()
	if identity.GetName() != name || identity.GetUid() == "" {
		return "", false, fmt.Errorf("read claim %q: PolicyService returned an invalid Identity", claimKey)
	}
	return identity.GetUid(), true, nil
}

func (c *Client) Release(ctx context.Context, identityUID, claimKey string) error {
	if _, err := c.policy.ReleaseIdentityClaim(ctx, &policypb.ReleaseIdentityClaimRequest{IdentityUid: identityUID, ClaimKey: claimKey}); err != nil {
		return fmt.Errorf("release claim %q on Identity %q: %w", claimKey, identityUID, classify(err))
	}
	return nil
}

func (c *Client) Sync(ctx context.Context, list func(ctx context.Context) ([]Claim, error)) ([]Claim, error) {
	// Cancelling on every early return aborts the stream, which the server treats as a sync that changed nothing.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.policy.SyncIdentityClaims(ctx)
	if err != nil {
		return nil, fmt.Errorf("open claim sync: %w", classify(err))
	}
	listed, err := list(ctx)
	if err != nil {
		return nil, fmt.Errorf("list claimed objects: %w", err)
	}
	claims := listed
	for {
		chunk := claims[:min(chunkSize, len(claims))]
		claims = claims[len(chunk):]
		request := &policypb.SyncIdentityClaimsRequest{Last: len(claims) == 0}
		for _, claim := range chunk {
			request.Claims = append(request.Claims, &policypb.IdentityClaim{IdentityUid: claim.Identity.UID, ClaimKey: claim.Key})
		}
		if err := stream.Send(request); err != nil {
			// The server's status is only visible from the receive side.
			if errors.Is(err, io.EOF) {
				_, err = stream.CloseAndRecv()
			}
			return nil, fmt.Errorf("send claim sync: %w", classify(err))
		}
		if request.Last {
			break
		}
	}
	response, err := stream.CloseAndRecv()
	if err != nil {
		return nil, fmt.Errorf("complete claim sync: %w", classify(err))
	}
	if len(response.GetGone()) == 0 {
		return nil, nil
	}
	// Gone echoes the wire reference. Restore labels from the owner's
	// snapshot, even after the Identity is deleted and its name reused.
	type ref struct{ uid, key string }
	labels := make(map[ref]string, len(listed))
	for _, claim := range listed {
		labels[ref{claim.Identity.UID, claim.Key}] = claim.Identity.Name
	}
	var gone []Claim
	for _, claim := range response.GetGone() {
		id := ref{claim.GetIdentityUid(), claim.GetClaimKey()}
		gone = append(gone, Claim{Identity: auth.Identity{Name: labels[id], UID: id.uid}, Key: id.key})
	}
	return gone, nil
}

// classify wraps err with ErrUnavailable when its gRPC status says PolicyService did not answer.
func classify(err error) error {
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded:
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return err
}
