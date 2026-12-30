package rpc

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	pgtest "github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
	"github.com/agentydragon/ducktape/agentplane/thread_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/thread_service/migrations"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

var database *pgtest.Database

func TestMain(m *testing.M) { os.Exit(pgtest.RunIntegrationTests(m.Run, migrations.Up, &database)) }

type identities map[string]string

// Supply a fixed workload at the resolver boundary. Service callers still use mTLS.
type workload struct{}

func (workload) ResolveSubject(context.Context) (auth.Subject, error) {
	return auth.IdentityPrincipal{Identity: auth.Identity{Name: "coder", UID: "uid"}}, nil
}

func (i identities) GetIdentityUID(_ context.Context, name string) (string, bool, error) {
	v, ok := i[name]
	return v, ok, nil
}

func (i identities) GetIdentityName(_ context.Context, uid string) (string, bool, error) {
	for name, current := range i {
		if current == uid {
			return name, true, nil
		}
	}
	return "", false, nil
}

func (i identities) lookupUID(uid string) (auth.Identity, bool, error) {
	for name, current := range i {
		if current == uid {
			return auth.Identity{Name: name, UID: current}, true, nil
		}
	}
	return auth.Identity{}, false, nil
}

func TestAuthoredThread(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db, err := postgres.Open(ctx, database.URL, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	changes := wakeups.NewHub(t, database.URL, store.ChangesChannel)
	ids := identities{"coder": "uid", "other": "uid2", "writer": "uid3"}
	methods, err := Methods(workload{}, ids, &delegationconfig.ServiceDelegation{
		DirectTools: proto.Bool(true), Actors: []*delegationconfig.ServiceDelegator{{SpiffeId: proto.String(peertls.ActionsURI)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range grpcmethods.Of(pb.ThreadService_ServiceDesc) {
		if _, ok := methods[method.Name]; !ok {
			t.Fatalf("missing policy for %s", method.Name)
		}
	}
	server := grpcmethods.ServeTLS(t, peertls.ThreadsURI, methods, func(g *grpc.Server) {
		pb.RegisterThreadServiceServer(g, &Service{Store: store.New(db, ids.lookupUID), Changes: changes, Timeout: 5 * time.Second, Lease: time.Minute})
	}, peertls.AppURI, peertls.ActionsURI, peertls.CentralSamplerURI, peertls.MCPEdgeURI)
	app := pb.NewThreadServiceClient(grpcmethods.AsCaller(server, peertls.AppURI))
	actions := pb.NewThreadServiceClient(grpcmethods.AsCaller(server, peertls.ActionsURI))
	agent := &identitypb.Identity{Name: "coder", Uid: "uid"}
	legacy := grpcmethods.WithActionDelegation(t, ctx, auth.Identity{Name: "coder", UID: "uid"})
	id := uuid.NewString()
	create := &pb.CreateThreadRequest{ThreadId: id, Agent: agent}
	if _, err := app.CreateThread(ctx, create); err != nil {
		t.Fatal(err)
	}
	session := &delegationpb.Delegation{EffectiveCaller: &delegationpb.Delegation_Identity{Identity: agent}, Provenance: &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: uuid.NewString()}}}
	connection := &delegationpb.Delegation{EffectiveCaller: &delegationpb.Delegation_Identity{Identity: agent}, Provenance: &delegationpb.Delegation_Connection{Connection: &delegationpb.ConnectionProvenance{ConnectionId: uuid.NewString(), GrantId: uuid.NewString()}}}
	delegated := func(d *delegationpb.Delegation) context.Context {
		t.Helper()
		raw, err := auth.MarshalDelegation(d)
		if err != nil {
			t.Fatal(err)
		}
		return metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(raw))
	}
	for _, host := range []struct {
		actor        string
		valid, wrong *delegationpb.Delegation
	}{{peertls.CentralSamplerURI, session, connection}, {peertls.MCPEdgeURI, connection, session}} {
		client := pb.NewThreadServiceClient(grpcmethods.AsCaller(server, host.actor))
		read := &pb.ReadThreadRequest{ThreadId: id}
		if _, err := client.ReadThread(delegated(host.valid), read); err != nil {
			t.Fatal(err)
		}
		for _, bad := range []context.Context{ctx, legacy, delegated(host.wrong)} {
			if _, err := client.ReadThread(bad, read); err == nil {
				t.Fatalf("%s accepted wrong provenance", host.actor)
			}
		}
		foreign := proto.CloneOf(host.valid)
		foreign.EffectiveCaller = &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Uid: "uid2"}}
		if _, err := client.ReadThread(delegated(foreign), read); err == nil {
			t.Fatal("read another agent's thread")
		}
		write := &pb.PostThreadMessageRequest{ThreadId: id, IdempotencyKey: uuid.NewString(), Body: "direct"}
		for _, bad := range []context.Context{ctx, legacy, delegated(host.wrong), delegated(foreign)} {
			if _, err := client.PostThreadMessage(bad, write); err == nil {
				t.Fatal("unauthorized direct write")
			}
		}
		if _, err := client.CreateThread(delegated(host.valid), create); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("unannotated method: %v", err)
		}
		// Exercise mutations on a separate thread so the watch test below
		// still begins with the untouched original thread.
		write.ThreadId = uuid.NewString()
		if _, err := app.CreateThread(ctx, &pb.CreateThreadRequest{ThreadId: write.ThreadId, Agent: &identitypb.Identity{Name: "writer", Uid: "uid3"}}); err != nil {
			t.Fatal(err)
		}
		foreign.EffectiveCaller = &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: "writer", Uid: "uid3"}}
		writer := delegated(foreign)
		first, err := client.PostThreadMessage(writer, write)
		if err != nil {
			t.Fatal(err)
		}
		retry, err := client.PostThreadMessage(writer, write)
		if err != nil || !proto.Equal(first, retry) {
			t.Fatalf("post replay: %v %v", retry, err)
		}
		write.Body = "changed"
		if _, err := client.PostThreadMessage(writer, write); status.Code(err) != codes.AlreadyExists {
			t.Fatalf("conflicting replay: %v", err)
		}
	}
	if _, err := actions.CreateThread(legacy, create); err == nil {
		t.Fatal("delegated thread creation")
	}
	if _, err := actions.ReadThread(legacy, &pb.ReadThreadRequest{ThreadId: id}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("retired Action delegation: %v", err)
	}
	sampler := pb.NewThreadServiceClient(grpcmethods.AsCaller(server, peertls.CentralSamplerURI))
	asAgent := delegated(session)
	unrelated := proto.CloneOf(session)
	unrelated.EffectiveCaller = &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: "other", Uid: "uid2"}}
	other := delegated(unrelated)
	if list, err := sampler.ListThreads(other, &pb.ListThreadsRequest{IncludeClosed: true}); err != nil || len(list.Threads) != 0 {
		t.Fatalf("unrelated Identity: %v %v", list, err)
	}
	if _, err := sampler.ReadThread(other, &pb.ReadThreadRequest{ThreadId: id}); status.Code(err) != codes.NotFound {
		t.Fatalf("other reader: %v", err)
	}
	direct := pb.NewThreadServiceClient(grpcmethods.AsCaller(server, ""))
	inventory, err := direct.WatchThreads(ctx, &pb.WatchThreadsRequest{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	window := func(want, removed string) *pb.Thread {
		t.Helper()
		f, err := inventory.Recv()
		if err != nil || f.GetUpsert().GetThreadId() != want {
			t.Fatalf("want upsert %s: %v %v", want, f, err)
		}
		if removed != "" {
			if drop, err := inventory.Recv(); err != nil || drop.GetRemoved() != removed {
				t.Fatalf("want removal %s: %v %v", removed, drop, err)
			}
		}
		if end, err := inventory.Recv(); err != nil || end.GetCaughtUp() == nil {
			t.Fatalf("want checkpoint: %v %v", end, err)
		}
		return f.GetUpsert()
	}
	if initial := window(id, ""); initial.LastActivityAt == nil || !proto.Equal(initial.LastActivityAt, initial.CreatedAt) {
		t.Fatal(initial)
	}
	newer := "ffffffff-ffff-4fff-bfff-ffffffffffff"
	if _, err := app.CreateThread(ctx, &pb.CreateThreadRequest{ThreadId: newer, Agent: agent}); err != nil {
		t.Fatal(err)
	}
	window(newer, id)
	listed, err := direct.ListThreads(ctx, &pb.ListThreadsRequest{Limit: 1})
	if err != nil || len(listed.Threads) != 1 || listed.Threads[0].ThreadId != newer {
		t.Fatalf("newest first: %v %v", listed, err)
	}
	next, err := sampler.ListThreads(asAgent, &pb.ListThreadsRequest{AfterThreadId: newer})
	if err != nil || len(next.Threads) != 1 || next.Threads[0].ThreadId != id {
		t.Fatalf("exclusive list cursor: %v %v", next, err)
	}

	post := &pb.PostThreadMessageRequest{ThreadId: id, Body: "first", IdempotencyKey: "post"}
	first, err := sampler.PostThreadMessage(asAgent, post)
	if err != nil {
		t.Fatal(err)
	}
	if active := window(id, newer); !proto.Equal(active.LastActivityAt, first.Message.RecordedAt) {
		t.Fatal(active)
	}
	reordered, err := direct.ListThreads(ctx, &pb.ListThreadsRequest{Limit: 1})
	if err != nil || len(reordered.Threads) != 1 || reordered.Threads[0].ThreadId != id {
		t.Fatalf("recent post moves older thread first: %v %v", reordered, err)
	}
	second, err := app.PostThreadMessage(ctx, &pb.PostThreadMessageRequest{ThreadId: id, Body: "second", IdempotencyKey: "post"})
	if err != nil {
		t.Fatal(err)
	}
	window(id, "")
	watch, err := direct.WatchThread(ctx, &pb.WatchThreadRequest{ThreadId: id, AfterChange: second.Message.Change})
	if err != nil {
		t.Fatal(err)
	}
	edit := &pb.EditThreadMessageRequest{ThreadId: id, MessageId: first.Message.MessageId, ExpectedRevision: 1, Body: "corrected", IdempotencyKey: "edit"}
	if _, err := app.EditThreadMessage(ctx, edit); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("wrong author: %v", err)
	}
	updated, err := sampler.EditThreadMessage(asAgent, edit)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := watch.Recv()
	if err != nil || !proto.Equal(frame.Message, updated.Message) || frame.Message.Change != 3 || frame.Message.Position != 1 {
		t.Fatalf("edit watch %v %v", frame, err)
	}

	retry, err := sampler.PostThreadMessage(asAgent, post)
	if err != nil || !proto.Equal(retry, first) {
		t.Fatalf("post receipt %v %v", retry, err)
	}
	editRetry, err := sampler.EditThreadMessage(asAgent, edit)
	if err != nil || !proto.Equal(editRetry, updated) {
		t.Fatalf("edit receipt: %v %v", editRetry, err)
	}
	edit.IdempotencyKey = "stale"
	if _, err := sampler.EditThreadMessage(asAgent, edit); status.Code(err) != codes.Aborted {
		t.Fatalf("stale edit: %v", err)
	}
	latest, err := app.ReadThread(ctx, &pb.ReadThreadRequest{ThreadId: id})
	if err != nil || len(latest.Messages) != 2 || !proto.Equal(latest.Messages[1], updated.Message) {
		t.Fatalf("latest: %v %v", latest, err)
	}
	before, err := sampler.ReadThread(asAgent, &pb.ReadThreadRequest{
		ThreadId: id, Cursor: &pb.ReadThreadRequest_BeforePosition{BeforePosition: second.Message.Position},
	})
	if err != nil || len(before.Messages) != 1 || !proto.Equal(before.Messages[0], updated.Message) {
		t.Fatalf("page before second message: %v %v", before, err)
	}
	old, err := sampler.ReadThreadMessage(asAgent, &pb.ReadThreadMessageRequest{ThreadId: id, MessageId: first.Message.MessageId, Revision: 1})
	if err != nil || !proto.Equal(old.Message, first.Message) {
		t.Fatalf("old: %v %v", old, err)
	}
	observer, err := app.WatchThread(ctx, &pb.WatchThreadRequest{ThreadId: id, AfterChange: second.Message.Change, IncludeThread: true})
	if err != nil {
		t.Fatal(err)
	}
	if update, err := observer.Recv(); err != nil || !proto.Equal(update.Message, updated.Message) {
		t.Fatalf("browser replay: %v %v", update, err)
	}
	if snapshot, err := observer.Recv(); err != nil || !proto.Equal(snapshot.Thread, latest.Thread) {
		t.Fatalf("browser checkpoint: %v %v", snapshot, err)
	}
	window(id, "")
	closeReq := &pb.SetThreadClosedRequest{ThreadId: id, Closed: proto.Bool(true)}
	if _, err := sampler.SetThreadClosed(asAgent, closeReq); err == nil {
		t.Fatal("agent closed Thread")
	}
	for range 2 {
		if _, err := app.SetThreadClosed(ctx, closeReq); err != nil {
			t.Fatal(err)
		}
	}
	window(newer, id)
	if snapshot, err := observer.Recv(); err != nil || snapshot.Thread.GetClosedAt() == nil || snapshot.Thread.LastChange != 3 || snapshot.Thread.LifecycleVersion != 1 {
		t.Fatalf("closed checkpoint: %v %v", snapshot, err)
	}
	if all, err := app.ListThreads(ctx, &pb.ListThreadsRequest{IncludeClosed: true, Limit: 1}); err != nil || len(all.Threads) != 1 || all.Threads[0].ClosedAt == nil {
		t.Fatalf("include closed: %v %v", all, err)
	}
	if retry, err := sampler.PostThreadMessage(asAgent, post); err != nil || !proto.Equal(retry, first) {
		t.Fatalf("receipt after close: %v %v", retry, err)
	}
	reply := &pb.PostThreadMessageRequest{ThreadId: id, Body: "late reply", IdempotencyKey: "late"}
	if _, err := sampler.PostThreadMessage(asAgent, reply); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("late reply: %v", err)
	}
	if _, err := app.EditThreadMessage(ctx, &pb.EditThreadMessageRequest{ThreadId: id, MessageId: second.Message.MessageId, ExpectedRevision: 1, Body: "late edit", IdempotencyKey: "late-edit"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("late edit: %v", err)
	}
	if history, err := sampler.ReadThread(asAgent, &pb.ReadThreadRequest{ThreadId: id}); err != nil || len(history.Messages) != 2 || history.Thread.ClosedAt == nil {
		t.Fatalf("closed history %v %v", history, err)
	}
	if _, err := app.SetThreadClosed(ctx, &pb.SetThreadClosedRequest{ThreadId: id, Closed: proto.Bool(false), ExpectedLifecycleVersion: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SetThreadClosed(ctx, closeReq); status.Code(err) != codes.Aborted {
		t.Fatalf("stale close: %v", err)
	}
	window(id, newer)
	if snapshot, err := observer.Recv(); err != nil || snapshot.Thread.GetClosedAt() != nil || snapshot.Thread.GetLifecycleVersion() != 2 {
		t.Fatalf("reopened checkpoint: %v %v", snapshot, err)
	}
	if _, err := app.RevokeParticipant(ctx, &pb.RevokeParticipantRequest{ThreadId: id, Agent: agent}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.CreateThread(ctx, create); err != nil {
		t.Fatal(err)
	}
	if _, err := sampler.PostThreadMessage(asAgent, post); status.Code(err) != codes.NotFound {
		t.Fatalf("revoked: %v", err)
	}
	if list, err := sampler.ListThreads(asAgent, &pb.ListThreadsRequest{IncludeClosed: true}); err != nil || len(list.Threads) != 1 || list.Threads[0].ThreadId != newer {
		t.Fatalf("membership after revocation: %v %v", list, err)
	}
	window(newer, id)
	if revoked, err := observer.Recv(); err != nil || !revoked.GetThread().GetRevoked() {
		t.Fatalf("revocation: %v %v", revoked, err)
	}
	if _, err := watch.Recv(); status.Code(err) != codes.NotFound {
		t.Fatalf("watch after revocation: %v", err)
	}
}

func TestThreadAgentUID(t *testing.T) {
	ctx := t.Context()
	db, err := postgres.Open(ctx, database.URL, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id := uuid.NewString()
	agent := &identitypb.Identity{Name: "worker", Uid: "original"}
	uid := &identitypb.Identity{Uid: agent.Uid}
	wrong := &identitypb.Identity{Name: "other", Uid: agent.Uid}
	successor := &identitypb.Identity{Name: agent.Name, Uid: "replacement"}
	ids := identities{agent.Name: agent.Uid}
	s := &Service{Store: store.New(db, ids.lookupUID), Timeout: 5 * time.Second}
	create := func(ref *identitypb.Identity) (*pb.Thread, error) {
		out, err := s.CreateThread(ctx, &pb.CreateThreadRequest{ThreadId: id, Agent: ref})
		return out.GetThread(), err
	}
	revoke := func(ref *identitypb.Identity) error {
		_, err := s.RevokeParticipant(ctx, &pb.RevokeParticipantRequest{ThreadId: id, Agent: ref})
		return err
	}
	for _, ref := range []*identitypb.Identity{{Name: agent.Name}, {Uid: agent.Uid, Name: " "}} {
		if _, err := create(ref); status.Code(err) != codes.InvalidArgument || status.Code(revoke(ref)) != codes.InvalidArgument {
			t.Fatalf("invalid reference %v: %v", ref, err)
		}
	}
	for _, ref := range []*identitypb.Identity{wrong, successor} {
		if _, err := create(ref); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("unverified binding %v: %v", ref, err)
		}
	}
	created, err := create(uid)
	if err != nil || !proto.Equal(created.GetAgent(), agent) {
		t.Fatalf("resolved binding: %v %v", created, err)
	}
	member := store.Participant{Agent: uid}
	post := store.Mutation{ThreadID: id, Key: "post", Body: "hello"}
	first, err := s.Store.Write(ctx, member, post)
	if err != nil || !proto.Equal(first.GetAgent(), agent) {
		t.Fatalf("attribution: %v %v", first, err)
	}
	list, err := s.Store.List(ctx, member, "", 10, false)
	if err != nil || len(list.Threads) != 1 || list.Threads[0].ThreadId != id {
		t.Fatalf("membership: %v %v", list, err)
	}

	snapshot, err := s.Store.Read(ctx, member, &pb.ReadThreadRequest{ThreadId: id, Limit: 1})
	if err != nil || len(snapshot.Messages) != 1 || !proto.Equal(snapshot.Messages[0], first) {
		t.Fatalf("UID-only read: %v %v", snapshot, err)
	}

	ids[agent.Name] = successor.Uid
	for _, ref := range []*identitypb.Identity{wrong, successor} {
		if _, err := create(ref); status.Code(err) != codes.AlreadyExists {
			t.Fatalf("conflicting retry %v: %v", ref, err)
		}
		if err := revoke(ref); status.Code(err) != codes.NotFound {
			t.Fatalf("conflicting revocation %v: %v", ref, err)
		}
		p := store.Participant{Agent: ref}
		if visible, err := s.Store.List(ctx, p, "", 10, false); err != nil || len(visible.Threads) != 0 {
			t.Fatalf("list by %v: %v %v", ref, visible, err)
		}
		if _, err := s.Store.Read(ctx, p, &pb.ReadThreadRequest{ThreadId: id}); status.Code(failure(err)) != codes.NotFound {
			t.Fatalf("read by %v: %v", ref, err)
		}
		if _, err := s.Store.Write(ctx, p, post); status.Code(failure(err)) != codes.NotFound {
			t.Fatalf("receipt by %v: %v", ref, err)
		}
	}
	if _, err := s.CreateThread(ctx, &pb.CreateThreadRequest{ThreadId: uuid.NewString(), Agent: agent}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("replaced Identity: %v", err)
	}
	s.Store = store.New(db, func(string) (auth.Identity, bool, error) {
		t.Fatal("retained membership must not consult the live Identity view")
		return auth.Identity{}, false, nil
	})
	for _, ref := range []*identitypb.Identity{uid, agent} {
		if err := revoke(ref); err != nil {
			t.Fatal(err)
		}
		retry, err := create(ref)
		if err != nil || !retry.GetRevoked() || !proto.Equal(retry.GetAgent(), agent) {
			t.Fatalf("retained binding: %v %v", retry, err)
		}
	}
	if _, err := s.Store.Write(ctx, member, post); status.Code(failure(err)) != codes.NotFound {
		t.Fatalf("revoked receipt: %v", err)
	}
}

func TestThreadWithoutCurrentIdentities(t *testing.T) {
	ctx := t.Context()
	db, err := postgres.Open(ctx, database.URL, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Service{Timeout: time.Second, Store: store.New(db, func(string) (auth.Identity, bool, error) {
		return auth.Identity{}, false, context.DeadlineExceeded
	})}
	id := uuid.NewString()
	bound := &pb.CreateThreadRequest{ThreadId: id, Agent: &identitypb.Identity{Uid: "agent"}}
	if _, err := s.CreateThread(ctx, bound); status.Code(err) != codes.Unavailable {
		t.Fatalf("stale Identity view: %v", err)
	}
	for range 2 {
		out, err := s.CreateThread(ctx, &pb.CreateThreadRequest{ThreadId: id})
		if err != nil || out.GetThread().GetAgent() != nil {
			t.Fatalf("operator-only thread: %v %v", out, err)
		}
	}
	if _, err := s.CreateThread(ctx, bound); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("cannot add an agent on retry: %v", err)
	}
}
