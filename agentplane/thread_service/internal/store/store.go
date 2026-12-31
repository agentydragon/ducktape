// Package store implements the ordered revision log for authored Threads.
package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
	"github.com/agentydragon/ducktape/agentplane/thread_service/internal/sqlcdb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ChangesChannel carries a Thread ID after each commit that changes what its watchers read.
const ChangesChannel = "agentplane_authored_thread_changes"

type LookupUID func(string) (auth.Identity, bool, error)

type Store struct {
	lookupUID LookupUID
	db        *sql.DB
	queries   *sqlcdb.Queries
}

func New(db *sql.DB, lookupUID LookupUID) Store {
	return Store{db: db, queries: sqlcdb.New(db), lookupUID: lookupUID}
}

// Participant represents either the operator or one exact Identity.
type Participant struct {
	Operator bool
	Agent    *identitypb.Identity
	// AdminRead widens only the read scope; it never changes authorship.
	AdminRead bool
}

func thread(row sqlcdb.Thread) *pb.Thread {
	t := &pb.Thread{ThreadId: row.ThreadID, Revoked: row.Revoked, LastChange: row.LastChange, CreatedAt: timestamppb.New(row.CreatedAt)}
	t.LifecycleVersion = row.LifecycleVersion
	if row.ClosedAt != nil {
		t.ClosedAt = timestamppb.New(*row.ClosedAt)
	}
	if row.AgentUID != nil {
		t.Agent = &identitypb.Identity{Name: *row.AgentName, Uid: *row.AgentUID}
	}
	return t
}

func (s Store) Create(ctx context.Context, r *pb.CreateThreadRequest) (*pb.Thread, error) {
	// Resolve new bindings only. A retained binding remains authoritative
	// even after the Identity is deleted or its name reused.
	existing, err := s.queries.GetThread(ctx, Participant{Operator: true}.lookup(r.ThreadId))
	var name string
	switch {
	case err == nil:
		agent := thread(existing.Thread).Agent
		if agent.GetUid() != r.Agent.GetUid() || (r.Agent.GetName() != "" && agent.GetName() != r.Agent.GetName()) {
			return nil, status.Error(codes.AlreadyExists, "thread ID already bound")
		}
		name = agent.GetName()
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	case r.Agent != nil:
		id, found, err := s.lookupUID(r.Agent.Uid)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "Identity view unavailable")
		}
		if !found || id.UID != r.Agent.Uid || id.Name == "" || (r.Agent.Name != "" && r.Agent.Name != id.Name) {
			return nil, status.Error(codes.FailedPrecondition, "agent does not match a live Identity")
		}
		name = id.Name
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q := s.queries.WithTx(tx)
	row, err := q.CreateThread(ctx, r.ThreadId, name, r.Agent.GetUid())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.AlreadyExists, "thread ID already bound")
	}
	if err != nil {
		return nil, err
	}
	// A retry may return an existing Thread that already has messages.
	t := thread(row)
	t.LastActivityAt = t.CreatedAt
	if row.LastChange > 0 {
		current, err := q.GetThread(ctx, Participant{Operator: true}.lookup(r.ThreadId))
		if err != nil {
			return nil, err
		}
		t.LastActivityAt = timestamppb.New(current.LastActivityAt)
	}
	if err := postgres.Notify(ctx, tx, ChangesChannel, r.ThreadId); err != nil {
		return nil, err
	}
	return t, tx.Commit()
}

// SetClosed serializes with message writes and appends the transition atomically.
// An old request cannot undo a subsequent transition after a lost response.
func (s Store) SetClosed(ctx context.Context, r *pb.SetThreadClosedRequest) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := s.queries.WithTx(tx)
	row, err := q.LockThread(ctx, sqlcdb.LockThreadParams(Participant{Operator: true}.lookup(r.ThreadId)))
	if err != nil {
		return err
	}
	if (row.ClosedAt != nil) == r.GetClosed() {
		return nil
	}
	if row.LifecycleVersion != r.ExpectedLifecycleVersion {
		return status.Error(codes.Aborted, "Thread state changed")
	}
	if err := q.SetThreadClosed(ctx, r.GetClosed(), r.ThreadId); err != nil {
		return err
	}
	if err := postgres.Notify(ctx, tx, ChangesChannel, r.ThreadId); err != nil {
		return err
	}
	return tx.Commit()
}

func (s Store) Revoke(ctx context.Context, r *pb.RevokeParticipantRequest) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := s.queries.WithTx(tx).RevokeParticipant(ctx, r.ThreadId, r.Agent.GetUid(), r.Agent.GetName()); err != nil {
		return err
	}
	if err := postgres.Notify(ctx, tx, ChangesChannel, r.ThreadId); err != nil {
		return err
	}
	return tx.Commit()
}

func (s Store) List(ctx context.Context, p Participant, after string, limit int32, includeClosed bool) (*pb.ListThreadsResponse, error) {
	rows, err := s.queries.ListThreads(ctx, sqlcdb.ListThreadsParams{
		IsOperator: p.Operator || p.AdminRead, AgentName: p.Agent.GetName(), AgentUID: p.Agent.GetUid(), AfterID: after, IncludeClosed: includeClosed, PageSize: limit,
	})
	if err != nil {
		return nil, err
	}
	out := new(pb.ListThreadsResponse)
	for _, row := range rows {
		t := thread(row.Thread)
		t.LastActivityAt = timestamppb.New(row.LastActivityAt)
		out.Threads = append(out.Threads, t)
	}
	return out, nil
}

func (p Participant) lookup(id string) sqlcdb.GetThreadParams {
	return sqlcdb.GetThreadParams{ThreadID: id, IsOperator: p.Operator || p.AdminRead, AgentName: p.Agent.GetName(), AgentUID: p.Agent.GetUid()}
}

func message(row sqlcdb.Revision, t *pb.Thread) *pb.Message {
	m := &pb.Message{MessageId: row.MessageID, Position: row.Position, Revision: row.Revision, Change: row.ChangeNo, Body: row.Body, RecordedAt: timestamppb.New(row.RecordedAt)}
	if row.ByAgent {
		m.Agent = t.Agent
	}
	if row.ActionRequestID != nil && row.ActionExecutionID != nil {
		m.Action = &delegationpb.ActionProvenance{RequestId: *row.ActionRequestID, ExecutionId: *row.ActionExecutionID}
	}
	return m
}

func get(ctx context.Context, q *sqlcdb.Queries, t *pb.Thread, id string, rev int64) (*pb.Message, error) {
	row, err := q.GetRevision(ctx, sqlcdb.GetRevisionParams{ThreadID: t.ThreadId, MessageID: id, Revision: rev, Head: t.LastChange})
	if err != nil {
		return nil, err
	}
	return message(row, t), nil
}

func (s Store) Get(ctx context.Context, p Participant, r *pb.ReadThreadMessageRequest) (*pb.Message, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q := s.queries.WithTx(tx)
	row, err := q.GetThread(ctx, p.lookup(r.ThreadId))
	if err != nil {
		return nil, err
	}
	return get(ctx, q, thread(row.Thread), r.MessageId, r.Revision)
}

// Read pins an upper bound before selecting immutable revisions. A concurrent edit
// cannot replace a message in the snapshot or advance its catch-up cursor.
func (s Store) Read(ctx context.Context, p Participant, r *pb.ReadThreadRequest) (*pb.ReadThreadResponse, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q := s.queries.WithTx(tx)
	row, err := q.GetThread(ctx, p.lookup(r.ThreadId))
	if err != nil {
		return nil, err
	}
	t := thread(row.Thread)
	t.LastActivityAt = timestamppb.New(row.LastActivityAt)
	var rows []sqlcdb.Revision
	if after, ok := r.Cursor.(*pb.ReadThreadRequest_AfterChange); ok {
		if after.AfterChange > t.LastChange {
			return nil, status.Error(codes.OutOfRange, "change cursor exceeds thread head")
		}
		rows, err = q.Changes(ctx, sqlcdb.ChangesParams{ThreadID: t.ThreadId, Head: t.LastChange, AfterChange: after.AfterChange, PageSize: r.Limit})
	} else {
		rows, err = q.LatestMessages(ctx, sqlcdb.LatestMessagesParams{ThreadID: t.ThreadId, Head: t.LastChange, BeforePosition: r.GetBeforePosition(), PageSize: r.Limit})
	}
	if err != nil {
		return nil, err
	}
	out := &pb.ReadThreadResponse{Thread: t}
	for _, rev := range rows {
		out.Messages = append(out.Messages, message(rev, t))
	}
	return out, nil
}

type Mutation struct {
	ThreadID, Key, Body string
	// MessageID is empty on a post, set with Expected on an edit.
	MessageID string
	Expected  int64
	// Action is set for a delegated operator revision only.
	Action *delegationpb.ActionProvenance
}

func (s Store) Write(ctx context.Context, p Participant, w Mutation) (*pb.Message, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q := s.queries.WithTx(tx)
	row, err := q.LockThread(ctx, sqlcdb.LockThreadParams{
		ThreadID: w.ThreadID, IsOperator: p.Operator, AgentName: p.Agent.GetName(), AgentUID: p.Agent.GetUid(),
	})
	if err != nil {
		return nil, err
	}

	t := thread(row)
	// Look up the receipt before checking whether the edit is stale.
	// App and Action writes cannot replay each other's receipts.
	prior, err := q.MutationReceipt(ctx, sqlcdb.MutationReceiptParams{
		ThreadID: w.ThreadID, ByAgent: !p.Operator, RequestKey: w.Key, ActionWrite: w.Action != nil,
	})
	if err == nil {
		if prior.Body != w.Body || prior.Revision-1 != w.Expected || (w.MessageID != "" && prior.MessageID != w.MessageID) {
			return nil, status.Error(codes.AlreadyExists, "key already used for another mutation")
		}
		return message(prior, t), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if t.ClosedAt != nil {
		return nil, status.Error(codes.FailedPrecondition, "Thread closed")
	}
	pos := t.LastChange + 1
	if w.MessageID == "" {
		w.MessageID = uuid.NewString()
	} else {
		latest, err := get(ctx, q, t, w.MessageID, 0)
		if err != nil {
			return nil, err
		}
		if (latest.Agent == nil) != p.Operator {
			return nil, status.Error(codes.PermissionDenied, "only the author may edit a message")
		}
		if latest.Revision != w.Expected {
			return nil, status.Errorf(codes.Aborted, "current revision is %d", latest.Revision)
		}
		pos = latest.Position
	}
	if err := q.AdvanceHead(ctx, w.ThreadID); err != nil {
		return nil, err
	}
	input := sqlcdb.AppendRevisionParams{
		ThreadID: w.ThreadID, ChangeNo: t.LastChange + 1, MessageID: w.MessageID, Position: pos,
		Revision: w.Expected + 1, ByAgent: !p.Operator, RequestKey: w.Key, Body: w.Body,
	}
	if w.Action != nil {
		input.ActionRequestID = &w.Action.RequestId
		input.ActionExecutionID = &w.Action.ExecutionId
	}
	rev, err := q.AppendRevision(ctx, input)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.AlreadyExists, "key already used by a different write path")
	}
	if err != nil {
		return nil, err
	}
	if err := postgres.Notify(ctx, tx, ChangesChannel, w.ThreadID); err != nil {
		return nil, err
	}
	return message(rev, t), tx.Commit()
}
