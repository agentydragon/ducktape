package rpc

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	pgtest "github.com/agentydragon/ducktape/agentplane/testing/postgres"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
	"github.com/agentydragon/ducktape/agentplane/thread_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/thread_service/migrations"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

var threadsDB *pgtest.Database

func TestMain(m *testing.M) {
	os.Exit(pgtest.RunIntegrationTests(func() int { return policyservice.RunTests(m.Run) }, migrations.Up, &threadsDB))
}

type noThreadsWorkloads struct{}

func (noThreadsWorkloads) ResolveSubject(context.Context) (auth.Subject, error) {
	return nil, status.Error(codes.Unauthenticated, "test serves only service peers")
}

func TestThreadsAdminActionWritesAsTheOperator(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	db, err := postgres.Open(ctx, threadsDB.URL, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	policy := policyservice.New(t, "test-threads-policy", peertls.ThreadsURI)
	member := policy.CreateIdentityAndWait(t, "test-threads-member")
	const operatorName = "test-threads-operator"
	created, err := policy.Policy().CreateIdentity(ctx, &policypb.CreateIdentityRequest{
		Name: operatorName, Description: "test operator",
		OidcLogin: &resourcepb.OidcLogin{Issuer: "https://login.test.example", Subject: operatorName},
	})
	if err != nil {
		t.Fatal(err)
	}
	operatorUID := created.GetIdentity().GetIdentity().GetUid()
	manager := policy.Manager()
	set, err := manager.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{
		Name: "test-threads-admin",
		Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{
			Permission: &resourcepb.Grant_Admin{Admin: &resourcepb.AdminAccess{Services: []resourcepb.AdminAccess_Service{resourcepb.AdminAccess_SERVICE_THREADS}}},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := manager.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{
		Name: "test-threads-admin",
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: operatorUID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: set.GetPolicySet().GetIdentity().GetUid()}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ids := policy.View()
	health := watchhealth.New()
	watches := reader.NewWatches(health)
	feed, err := reader.WatchIdentityPolicy(watches, policy.Policy(), policy.Namespace(), ids)
	if err != nil {
		t.Fatal(err)
	}
	admins := adminaccess.NewIndex()
	reader.WatchRules(feed, admins)
	watchCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); watches.Run(watchCtx) }()
	defer func() { stop(); <-done }()
	hasGrant := func(id auth.Identity) bool {
		return health.Available() && adminaccess.Granted(admins, reader.Identity{UID: id.UID}, resourcepb.AdminAccess_SERVICE_THREADS)
	}
	waitGrant := func(want bool) {
		t.Helper()
		for {
			changed, healthChanged := admins.Changed(), health.Changed()
			if health.Available() && hasGrant(auth.Identity{UID: operatorUID}) == want {
				return
			}
			select {
			case <-changed:
			case <-healthChanged:
			case <-ctx.Done():
				t.Fatalf("Threads admin grant = %v: %v", want, ctx.Err())
			}
		}
	}
	waitGrant(true)

	methods, err := Methods(noThreadsWorkloads{}, ids, &delegationconfig.ServiceDelegation{
		Actors: []*delegationconfig.ServiceDelegator{{SpiffeId: new(peertls.ActionsURI)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	conn := grpcmethods.ServeTLS(t, peertls.ThreadsURI, methods, func(server *grpc.Server) {
		pb.RegisterThreadServiceServer(server, &Service{
			Store: store.New(db, ids.LookupUID), ActionAdmin: hasGrant, Timeout: 5 * time.Second,
		})
	}, peertls.AppURI, peertls.ActionsURI)
	app := pb.NewThreadServiceClient(grpcmethods.AsCaller(conn, peertls.AppURI))
	actions := pb.NewThreadServiceClient(grpcmethods.AsCaller(conn, peertls.ActionsURI))
	delegate := func(uid string) (context.Context, *delegationpb.ActionProvenance) {
		t.Helper()
		action := &delegationpb.ActionProvenance{RequestId: uuid.NewString(), ExecutionId: uuid.NewString()}
		wire, err := auth.MarshalDelegation(&delegationpb.Delegation{
			EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Uid: uid}},
			Provenance:      &delegationpb.Delegation_Action{Action: action},
		})
		if err != nil {
			t.Fatal(err)
		}
		return metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(wire)), action
	}

	private, shared := uuid.NewString(), uuid.NewString()
	if _, err := app.CreateThread(ctx, &pb.CreateThreadRequest{ThreadId: private}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.CreateThread(ctx, &pb.CreateThreadRequest{ThreadId: shared, Agent: &identitypb.Identity{Uid: member.UID}}); err != nil {
		t.Fatal(err)
	}
	postedAsAdmin, postAction := delegate(operatorUID)
	asMember, _ := delegate(member.UID)
	post := &pb.PostThreadMessageRequest{ThreadId: private, IdempotencyKey: "test-post", Body: "operator body"}
	if _, err := actions.PostThreadMessage(asMember, post); status.Code(err) != codes.NotFound {
		t.Fatalf("nonmember posted to operator-only Thread: %v", err)
	}
	revision, err := actions.PostThreadMessage(postedAsAdmin, post)
	if err != nil || revision.GetMessage().GetAgent() != nil || !proto.Equal(revision.GetMessage().GetAction(), postAction) {
		t.Fatalf("operator post and provenance: %v, %v", revision, err)
	}
	read, err := app.ReadThreadMessage(ctx, &pb.ReadThreadMessageRequest{ThreadId: private, MessageId: revision.GetMessage().GetMessageId()})
	if err != nil || !proto.Equal(read.GetMessage().GetAction(), postAction) {
		t.Fatalf("recorded post provenance: %v, %v", read, err)
	}
	if _, err := app.PostThreadMessage(ctx, post); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("App replayed an Action's write: %v", err)
	}
	appPost := &pb.PostThreadMessageRequest{ThreadId: shared, IdempotencyKey: "test-app", Body: "app note"}
	appNote, err := app.PostThreadMessage(ctx, appPost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actions.PostThreadMessage(postedAsAdmin, appPost); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("Action replayed an App write: %v", err)
	}
	asAdmin, editAction := delegate(operatorUID)
	edit := &pb.EditThreadMessageRequest{ThreadId: shared, MessageId: appNote.GetMessage().GetMessageId(), ExpectedRevision: 1, IdempotencyKey: "test-edit", Body: "operator revision"}
	if _, err := actions.EditThreadMessage(asMember, edit); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("member edited the operator's note: %v", err)
	}
	updated, err := actions.EditThreadMessage(asAdmin, edit)
	if err != nil || updated.GetMessage().GetAgent() != nil || !proto.Equal(updated.GetMessage().GetAction(), editAction) {
		t.Fatalf("operator edit and provenance: %v, %v", updated, err)
	}
	retryContext, _ := delegate(operatorUID)
	retry, err := actions.EditThreadMessage(retryContext, edit)
	if err != nil || !proto.Equal(retry.GetMessage(), updated.GetMessage()) {
		t.Fatalf("retry replaced the original Action provenance: %v, %v", retry, err)
	}
	note, err := actions.PostThreadMessage(asMember, &pb.PostThreadMessageRequest{ThreadId: shared, IdempotencyKey: "test-member", Body: "agent note"})
	if err != nil || note.GetMessage().GetAgent().GetUid() != member.UID {
		t.Fatalf("member post: %v, %v", note, err)
	}
	edit.MessageId, edit.IdempotencyKey = note.GetMessage().GetMessageId(), "test-foreign-edit"
	if _, err := actions.EditThreadMessage(asAdmin, edit); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("admin edited the agent's note: %v", err)
	}
	if _, err := manager.DeletePolicyBinding(ctx, &policypb.DeletePolicyBindingRequest{RecordUid: binding.GetBinding().GetIdentity().GetUid()}); err != nil {
		t.Fatal(err)
	}
	waitGrant(false)
	if _, err := actions.PostThreadMessage(postedAsAdmin, post); status.Code(err) != codes.NotFound {
		t.Fatalf("revoked admin still accessed the operator receipt: %v", err)
	}
}
