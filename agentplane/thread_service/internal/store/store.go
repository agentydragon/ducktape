// Package store implements the ordered revision log for authored Threads.
package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threads/threadspb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type Store struct{ DB *sql.DB }

// Participant represents either the operator or one exact Identity.
type Participant struct {
	Operator bool
	Agent    *identitypb.Identity
}

type scanner interface{ Scan(...any) error }

const threadFields = "thread_id, agent_name, agent_uid, revoked, last_change, created_at"

func thread(row scanner) (*pb.Thread, error) {
	t := new(pb.Thread)
	var name, uid sql.NullString
	var at time.Time
	if err := row.Scan(&t.ThreadId, &name, &uid, &t.Revoked, &t.LastChange, &at); err != nil {
		return nil, err
	}
	if uid.Valid {
		t.Agent = &identitypb.Identity{Name: name.String, Uid: uid.String}
	}
	t.CreatedAt = timestamppb.New(at)
	return t, nil
}

func (s Store) Create(ctx context.Context, r *pb.CreateThreadRequest) (*pb.Thread, error) {
	t, err := thread(s.DB.QueryRowContext(ctx, `INSERT INTO thread(thread_id,agent_name,agent_uid)
VALUES ($1,NULLIF($2,''),NULLIF($3,''))
ON CONFLICT (thread_id) DO UPDATE SET thread_id=EXCLUDED.thread_id
WHERE thread.agent_name IS NOT DISTINCT FROM EXCLUDED.agent_name AND thread.agent_uid IS NOT DISTINCT FROM EXCLUDED.agent_uid
RETURNING `+threadFields, r.ThreadId, r.Agent.GetName(), r.Agent.GetUid()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.AlreadyExists, "thread ID already bound")
	}
	return t, err
}

func (s Store) Revoke(ctx context.Context, r *pb.RevokeParticipantRequest) error {
	var id string
	return s.DB.QueryRowContext(ctx, "UPDATE thread SET revoked=true WHERE thread_id=$1 AND agent_name=$2 AND agent_uid=$3 RETURNING thread_id", r.ThreadId, r.Agent.GetName(), r.Agent.GetUid()).Scan(&id)
}

const member = "($1 OR (NOT revoked AND agent_name=$2 AND agent_uid=$3))"

func (s Store) List(ctx context.Context, p Participant, after string, limit int32) (*pb.ListThreadsResponse, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+threadFields+` FROM thread WHERE `+member+` AND thread_id>COALESCE(NULLIF($4,'')::uuid,'00000000-0000-0000-0000-000000000000') ORDER BY thread_id LIMIT $5`, p.Operator, p.Agent.GetName(), p.Agent.GetUid(), after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := new(pb.ListThreadsResponse)
	for rows.Next() {
		t, err := thread(rows)
		if err != nil {
			return nil, err
		}
		out.Threads = append(out.Threads, t)
	}
	return out, rows.Err()
}

func lookup(ctx context.Context, tx *sql.Tx, p Participant, id string, lock bool) (*pb.Thread, error) {
	query := "SELECT " + threadFields + " FROM thread WHERE " + member + " AND thread_id=$4"
	if lock {
		query += " FOR UPDATE"
	}
	return thread(tx.QueryRowContext(ctx, query, p.Operator, p.Agent.GetName(), p.Agent.GetUid(), id))
}

const fields = "message_id, position, revision, change_no, by_agent, body, recorded_at"

func message(row scanner, t *pb.Thread) (*pb.Message, error) {
	m := new(pb.Message)
	var agent bool
	var at time.Time
	if err := row.Scan(&m.MessageId, &m.Position, &m.Revision, &m.Change, &agent, &m.Body, &at); err != nil {
		return nil, err
	}
	if agent {
		m.Agent = t.Agent
	}
	m.RecordedAt = timestamppb.New(at)
	return m, nil
}

func get(ctx context.Context, tx *sql.Tx, t *pb.Thread, id string, rev int64) (*pb.Message, error) {
	return message(tx.QueryRowContext(ctx, `SELECT `+fields+` FROM revision
WHERE thread_id=$1 AND message_id=$2 AND ($3::bigint=0 OR revision=$3) AND change_no<=$4
ORDER BY revision DESC LIMIT 1`, t.ThreadId, id, rev, t.LastChange), t)
}

func (s Store) Get(ctx context.Context, p Participant, r *pb.ReadThreadMessageRequest) (*pb.Message, error) {
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	t, err := lookup(ctx, tx, p, r.ThreadId, false)
	if err != nil {
		return nil, err
	}
	return get(ctx, tx, t, r.MessageId, r.Revision)
}

// Read pins an upper bound before selecting immutable revisions. A concurrent edit
// cannot replace a message in the snapshot or advance its catch-up cursor.
func (s Store) Read(ctx context.Context, p Participant, r *pb.ReadThreadRequest) (*pb.ReadThreadResponse, error) {
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	t, err := lookup(ctx, tx, p, r.ThreadId, false)
	if err != nil {
		return nil, err
	}
	out := &pb.ReadThreadResponse{Thread: t}
	query := `SELECT DISTINCT ON (position) ` + fields + ` FROM revision WHERE thread_id=$1 AND change_no<=$2 AND ($3::bigint=0 OR position<$3) ORDER BY position DESC, revision DESC LIMIT $4`
	cursor := r.GetBeforePosition()
	if after, ok := r.Cursor.(*pb.ReadThreadRequest_AfterChange); ok {
		query = `SELECT ` + fields + ` FROM revision WHERE thread_id=$1 AND change_no<=$2 AND change_no>$3 ORDER BY change_no LIMIT $4`
		cursor = after.AfterChange
		if cursor > t.LastChange {
			return nil, status.Error(codes.OutOfRange, "change cursor exceeds thread head")
		}
	}
	rows, err := tx.QueryContext(ctx, query, t.ThreadId, t.LastChange, cursor, r.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		m, err := message(rows, t)
		if err != nil {
			return nil, err
		}
		out.Messages = append(out.Messages, m)
	}
	return out, rows.Err()
}

type Mutation struct {
	ThreadID, Key, Body string
	// MessageID is empty on a post, set with Expected on an edit.
	MessageID string
	Expected  int64
}

func (s Store) Write(ctx context.Context, p Participant, w Mutation) (*pb.Message, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	t, err := lookup(ctx, tx, p, w.ThreadID, true)
	if err != nil {
		return nil, err
	}

	// Look up the receipt before checking whether the edit is stale.
	prior, err := message(tx.QueryRowContext(ctx, "SELECT "+fields+" FROM revision WHERE thread_id=$1 AND by_agent=$2 AND request_key=$3", w.ThreadID, !p.Operator, w.Key), t)
	if err == nil {
		if prior.Body != w.Body || prior.Revision-1 != w.Expected || (w.MessageID != "" && prior.MessageId != w.MessageID) {
			return nil, status.Error(codes.AlreadyExists, "key already used for another mutation")
		}
		return prior, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	pos := t.LastChange + 1
	if w.MessageID == "" {
		w.MessageID = uuid.NewString()
	} else {
		latest, err := get(ctx, tx, t, w.MessageID, 0)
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
	if _, err := tx.ExecContext(ctx, "UPDATE thread SET last_change=last_change+1 WHERE thread_id=$1", w.ThreadID); err != nil {
		return nil, err
	}
	m, err := message(tx.QueryRowContext(ctx, `INSERT INTO revision(thread_id,change_no,message_id,position,revision,by_agent,request_key,body)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING `+fields, w.ThreadID, t.LastChange+1, w.MessageID, pos, w.Expected+1, !p.Operator, w.Key, w.Body), t)
	if err != nil {
		return nil, err
	}
	return m, tx.Commit()
}
