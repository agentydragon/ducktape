package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/httpbody"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

// HTTPBodyRetentionPolicy controls only optional provider_wire/received body copies. A zero
// ExpiresAfter retains a requested body indefinitely; Retain=false drops its bytes after preserving
// the hash-only journal reference.
type HTTPBodyRetentionPolicy struct {
	Retain       bool
	ExpiresAfter time.Duration
}

// ParseHTTPBodyRetention parses none, indefinite, or a positive integer duration in seconds,
// minutes, hours or days.
func ParseHTTPBodyRetention(value string) (HTTPBodyRetentionPolicy, error) {
	switch value {
	case "none":
		return HTTPBodyRetentionPolicy{}, nil
	case "indefinite":
		return HTTPBodyRetentionPolicy{Retain: true}, nil
	}
	duration, err := parseHTTPBodyDuration(value)
	if err != nil || duration <= 0 {
		return HTTPBodyRetentionPolicy{}, fmt.Errorf("http_body_retention must be none, indefinite, or a positive duration")
	}
	return HTTPBodyRetentionPolicy{Retain: true, ExpiresAfter: duration}, nil
}

func parseHTTPBodyDuration(value string) (time.Duration, error) {
	if len(value) < 2 || value[0] == '0' {
		return 0, errors.New("duration needs a positive integer and unit")
	}
	amount, err := strconv.ParseUint(value[:len(value)-1], 10, 64)
	if err != nil || amount == 0 {
		return 0, errors.New("duration needs a positive integer and unit")
	}
	var unit time.Duration
	switch value[len(value)-1:] {
	case "s":
		unit = time.Second
	case "m":
		unit = time.Minute
	case "h":
		unit = time.Hour
	case "d":
		unit = 24 * time.Hour
	default:
		return 0, errors.New("duration unit must be s, m, h or d")
	}
	if amount > uint64(math.MaxInt64)/uint64(unit) {
		return 0, errors.New("duration is too large")
	}
	return time.Duration(amount * uint64(unit)), nil
}

func httpBodyBoundary(entry *eventlogpb.EventEntry) *eventpb.BoundaryRecord {
	boundary := entry.GetEvent().GetBoundaryRecord()
	if boundary == nil || boundary.GetBoundary() != "provider_wire" || boundary.GetDirection() != "received" {
		return nil
	}
	return boundary
}

func (s *Store) isSamplerWriter(writer Writer) bool {
	service, ok := writer.(ServiceWriter)
	return ok && s.options.HTTPBodySamplerActor != "" && service.SPIFFEID == s.options.HTTPBodySamplerActor
}

// prepareHTTPBody creates the immutable journal representation without mutating the caller's entry.
// When policy is omitted, only digest-bearing Sampler events opt into the new representation; old
// inline events remain byte-for-byte unchanged. A configured policy also upgrades inline events.
func (s *Store) prepareHTTPBody(writer Writer, entry *eventlogpb.EventEntry) (*eventlogpb.EventEntry, []byte, error) {
	boundary := httpBodyBoundary(entry)
	if boundary == nil || !s.isSamplerWriter(writer) {
		return entry, nil, nil
	}
	if s.options.HTTPBodyRetention == nil && len(boundary.GetHttpBodySha256()) == 0 {
		return entry, nil, nil
	}
	reference, err := canonicalHTTPBodyEntry(entry)
	return reference, boundary.GetPayload(), err
}

// Replaying an inline event after a policy change can supply the same body
// as a digest-only event, or vice versa. Compare all other fields exactly.
func sameHTTPBodyReplay(stored, incoming *eventlogpb.EventEntry) bool {
	if httpBodyBoundary(stored) == nil || httpBodyBoundary(incoming) == nil {
		return false
	}
	left, err := canonicalHTTPBodyEntry(stored)
	if err != nil {
		return false
	}
	right, err := canonicalHTTPBodyEntry(incoming)
	return err == nil && proto.Equal(left, right)
}

func canonicalHTTPBodyEntry(entry *eventlogpb.EventEntry) (*eventlogpb.EventEntry, error) {
	boundary := httpBodyBoundary(entry)
	payload, digest := boundary.GetPayload(), boundary.GetHttpBodySha256()
	if len(digest) != 0 && len(digest) != sha256.Size {
		return nil, conflict("invalid HTTP body SHA-256 at %d", entry.GetCursor())
	}
	if len(payload) == 0 {
		// This is either an unavailable body or an empty legacy boundary.
		return entry, nil
	}
	computed := sha256.Sum256(payload)
	if len(digest) != 0 && !bytes.Equal(digest, computed[:]) {
		return nil, conflict("HTTP body SHA-256 mismatch at %d", entry.GetCursor())
	}
	reference := proto.CloneOf(entry)
	record := reference.GetEvent().GetBoundaryRecord()
	record.Payload, record.HttpBodySha256 = nil, computed[:]
	return reference, nil
}

func (s *Store) storeHTTPBody(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, entry *eventlogpb.EventEntry, payload []byte) error {
	if len(payload) == 0 {
		return nil
	}
	policy := HTTPBodyRetentionPolicy{Retain: true}
	if s.options.HTTPBodyRetention != nil {
		policy = *s.options.HTTPBodyRetention
	}
	if !policy.Retain {
		return nil
	}
	at := entry.GetEvent().GetAt()
	if at == nil && policy.ExpiresAfter > 0 {
		// An undated legacy fragment cannot prove it is still within the
		// retention window. Never start a fresh window on delivery.
		return nil
	}
	// An undated fragment retained indefinitely must still be treated as
	// undated if an operator later enables a finite window.
	var captureTime time.Time
	if at != nil {
		if err := at.CheckValid(); err != nil {
			return conflict("invalid event timestamp at %d", entry.GetCursor())
		}
		captureTime = at.AsTime()
	}
	var expiresAt any
	if policy.ExpiresAfter > 0 {
		expiresAt = captureTime.Add(policy.ExpiresAfter)
	}
	// Delayed exports can arrive after the capture-time deadline. The
	// reference still commits, but no expired body is inserted.
	storedPayload, err := httpbody.Encode(payload)
	if err != nil {
		return fmt.Errorf("encode retained HTTP body at %d: %w", entry.GetCursor(), err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO session_http_body
		(session_id, cursor, payload, original_bytes, captured_at, expires_at, payload_format)
		SELECT $1, $2, $3, $4, $5::timestamptz, $6::timestamptz, $7
		WHERE $6::timestamptz IS NULL OR $6::timestamptz > statement_timestamp()`,
		sessionID, entry.GetCursor(), storedPayload, len(payload), captureTime, expiresAt, httpbody.Zstd)
	return err
}

// httpBodyExpiry returns the same SQL predicate for page sizing, hydration and
// deletion. Only detached copies participate. An explicit policy always uses
// capture time, even for a row written under a different window. When a
// deployment omits the setting, keep honoring deadlines already committed.
func (s *Store) httpBodyExpiry(args ...any) (predicate, order string, params []any) {
	policy := s.options.HTTPBodyRetention
	switch {
	case policy == nil:
		return "expires_at IS NOT NULL AND expires_at <= statement_timestamp()", "expires_at", args
	case !policy.Retain:
		return "TRUE", "captured_at", args
	case policy.ExpiresAfter == 0:
		return "FALSE", "captured_at", args
	default:
		// Leave the indexed column bare and use the database clock for both
		// reads and cleanup. Only the bind position is interpolated.
		return fmt.Sprintf("captured_at <= statement_timestamp() - make_interval(secs => $%d)", len(args)+1),
			"captured_at", append(args, policy.ExpiresAfter.Seconds())
	}
}

// bodySize adds conservative protobuf framing overhead to a retained body when bounding Follow
// frames. It never undercounts a hydrated entry.
func bodySize(payloadBytes int) int { return payloadBytes + 16 }

func (s *Store) activeHTTPBodySizes(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, cursors []int64) (map[uint64]int, error) {
	if len(cursors) == 0 {
		return nil, nil
	}
	expired, _, args := s.httpBodyExpiry(sessionID, pq.Array(cursors))
	rows, err := tx.QueryContext(ctx, `SELECT cursor, COALESCE(original_bytes, octet_length(payload)) FROM session_http_body
		WHERE session_id=$1 AND cursor=ANY($2) AND NOT (`+expired+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sizes := make(map[uint64]int)
	for rows.Next() {
		var cursor uint64
		var size int
		if err := rows.Scan(&cursor, &size); err != nil {
			return nil, err
		}
		sizes[cursor] = size
	}
	return sizes, rows.Err()
}

// rehydrateHTTPBodies is called only after the History read has checked its caller's Session scope.
// Expiry is evaluated in the database query, so an expired body stays absent even before cleanup.
func (s *Store) rehydrateHTTPBodies(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, entries []*eventlogpb.EventEntry) error {
	var cursors []int64
	byCursor := make(map[uint64]*eventpb.BoundaryRecord)
	for _, entry := range entries {
		boundary := httpBodyBoundary(entry)
		if boundary == nil || len(boundary.GetHttpBodySha256()) != sha256.Size {
			continue
		}
		cursors = append(cursors, int64(entry.GetCursor()))
		byCursor[entry.GetCursor()] = boundary
	}
	if len(cursors) == 0 {
		return nil
	}
	expired, _, args := s.httpBodyExpiry(sessionID, pq.Array(cursors))
	rows, err := tx.QueryContext(ctx, `SELECT cursor, payload, payload_format, COALESCE(original_bytes, 0) FROM session_http_body
		WHERE session_id=$1 AND cursor=ANY($2) AND NOT (`+expired+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cursor uint64
		var storedPayload []byte
		var format httpbody.Format
		var originalBytes int
		if err := rows.Scan(&cursor, &storedPayload, &format, &originalBytes); err != nil {
			return err
		}
		boundary := byCursor[cursor]
		if boundary == nil {
			return fmt.Errorf("retained HTTP body has no journal reference at cursor %d", cursor)
		}
		payload, err := httpbody.Decode(storedPayload, format, originalBytes)
		if err != nil {
			return fmt.Errorf("decode retained HTTP body at cursor %d: %w", cursor, err)
		}
		computed := sha256.Sum256(payload)
		if !bytes.Equal(computed[:], boundary.GetHttpBodySha256()) {
			return fmt.Errorf("retained HTTP body content disagrees at cursor %d", cursor)
		}
		boundary.Payload = payload
	}
	return rows.Err()
}

// DeleteExpiredHTTPBodies deletes at most limit expired bodies and never edits journal entries.
func (s *Store) DeleteExpiredHTTPBodies(ctx context.Context, limit int) (int64, error) {
	if limit < 1 {
		return 0, fmt.Errorf("HTTP body cleanup limit must be positive")
	}
	expired, order, args := s.httpBodyExpiry(limit)
	result, err := s.db.ExecContext(ctx, `WITH expired AS (
		SELECT session_id, cursor FROM session_http_body
		WHERE `+expired+`
		ORDER BY `+order+`, session_id, cursor
		LIMIT $1 FOR UPDATE SKIP LOCKED
	)
	DELETE FROM session_http_body body USING expired
	WHERE body.session_id=expired.session_id AND body.cursor=expired.cursor`, args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// RunHTTPBodyExpiry removes expired optional copies in bounded batches. The retained journal and
// its hash references are never touched by this worker.
func (s *Store) RunHTTPBodyExpiry(ctx context.Context, interval time.Duration, batchSize int) {
	if interval <= 0 || batchSize < 1 {
		panic("History HTTP body cleanup interval and batch size must be positive")
	}
	for ctx.Err() == nil {
		deleted, err := s.DeleteExpiredHTTPBodies(ctx, batchSize)
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "History HTTP body expiry cleanup failed", "error", err)
		}
		if err == nil && deleted == int64(batchSize) {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}
