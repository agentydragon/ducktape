package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
)

const runtimeAssignmentBackfillBatch = 256

type runtimeAssignmentRowScanner interface {
	Scan(...any) error
}

type runtimeAssignmentColumns struct {
	generation      sql.NullInt64
	incarnationUID  sql.NullString
	host            sql.NullString
	port            sql.NullInt64
	expectedPeerURI sql.NullString
	admission       sql.NullString
	acceptedBootID  sql.NullString
}

func scanRuntimeAssignmentColumns(scanner runtimeAssignmentRowScanner, object *[]byte, version *string,
	templateUID *sql.NullString, identityName, identityUID *string, assignment *runtimeAssignmentColumns,
) error {
	return scanner.Scan(object, version, templateUID, identityName, identityUID,
		&assignment.generation, &assignment.incarnationUID, &assignment.host, &assignment.port,
		&assignment.expectedPeerURI, &assignment.admission, &assignment.acceptedBootID)
}

func (c runtimeAssignmentColumns) value() (*sandboxapi.RuntimeAssignment, error) {
	if !c.generation.Valid {
		return nil, nil
	}
	if !c.admission.Valid {
		return nil, errors.New("typed Runtime assignment has no admission")
	}
	admissionValue, ok := environmentpb.RuntimeAdmission_value["RUNTIME_ADMISSION_"+c.admission.String]
	if !ok {
		return nil, fmt.Errorf("typed Runtime assignment has unknown admission %q", c.admission.String)
	}
	assignment := &sandboxapi.RuntimeAssignment{
		Generation:      c.generation.Int64,
		IncarnationUID:  c.incarnationUID.String,
		Host:            c.host.String,
		Port:            int32(c.port.Int64),
		ExpectedPeerURI: c.expectedPeerURI.String,
		Admission:       environmentpb.RuntimeAdmission(admissionValue),
		AcceptedBootID:  c.acceptedBootID.String,
	}
	return normalizeRuntimeAssignment(assignment)
}

// normalizeRuntimeAssignment applies the legacy fixed-port default and the durable withdrawal shape.
func normalizeRuntimeAssignment(assignment *sandboxapi.RuntimeAssignment) (*sandboxapi.RuntimeAssignment, error) {
	if assignment == nil {
		return nil, nil
	}
	copy := *assignment
	if copy.Generation < 0 {
		return nil, errors.New("Runtime assignment generation is negative")
	}
	switch copy.Admission {
	case environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_UNSPECIFIED,
		environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_OBSERVE_ONLY,
		environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING,
		environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_DRAINING:
	default:
		return nil, fmt.Errorf("Runtime assignment admission %s is unknown", copy.Admission)
	}
	if copy.IncarnationUID == "" {
		copy.Host = ""
		copy.Port = 0
		copy.ExpectedPeerURI = ""
		copy.AcceptedBootID = ""
	} else {
		if copy.Port == 0 {
			copy.Port = sandboxapi.EnvironmentRuntimeServicePort
		}
		if copy.Port < 1 || copy.Port > 65535 {
			return nil, fmt.Errorf("Runtime assignment port %d is outside the TCP port range", copy.Port)
		}
	}
	return &copy, nil
}

func runtimeAssignmentsEqual(a, b *sandboxapi.RuntimeAssignment) (bool, error) {
	first, err := normalizeRuntimeAssignment(a)
	if err != nil {
		return false, err
	}
	second, err := normalizeRuntimeAssignment(b)
	if err != nil {
		return false, err
	}
	if first == nil || second == nil {
		return first == nil && second == nil, nil
	}
	return *first == *second, nil
}

func (s *Store) syncRuntimeAssignment(ctx context.Context, tx *sql.Tx, current, next *sandboxapi.Sandbox) error {
	if !s.typedAssignments {
		return nil
	}
	stored := current.Status.RuntimeAssignment
	desired := next.Status.RuntimeAssignment
	if desired == nil && stored != nil {
		if stored.IncarnationUID == "" {
			desired = stored
		} else {
			if stored.Generation == int64(^uint64(0)>>1) {
				return errors.New("Runtime assignment generation cannot advance after withdrawal")
			}
			desired = &sandboxapi.RuntimeAssignment{Generation: stored.Generation + 1}
		}
	}
	if desired == nil {
		return nil
	}

	encoded, err := normalizeRuntimeAssignment(desired)
	if err != nil {
		return err
	}
	next.Status.RuntimeAssignment = encoded
	if stored != nil {
		if encoded.Generation < stored.Generation {
			return fmt.Errorf("Runtime assignment generation %d is older than stored generation %d: %w",
				encoded.Generation, stored.Generation, ErrRuntimeAssignmentChanged)
		}
		if encoded.Generation == stored.Generation {
			equal, err := runtimeAssignmentsEqual(encoded, stored)
			if err != nil {
				return err
			}
			if !equal {
				return fmt.Errorf("Runtime assignment generation %d conflicts with its stored value: %w",
					encoded.Generation, ErrRuntimeAssignmentChanged)
			}
			return nil
		}
	}
	if stored == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO runtime_assignment
			(environment_uid, generation, incarnation_uid, host, port, expected_peer_uri, admission, accepted_boot_id)
			VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, 0), NULLIF($6, ''), $7, NULLIF($8, ''))`,
			next.UID, encoded.Generation, encoded.IncarnationUID, encoded.Host, encoded.Port,
			encoded.ExpectedPeerURI, runtimeAdmissionName(encoded.Admission), encoded.AcceptedBootID)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE runtime_assignment SET generation = $2, incarnation_uid = NULLIF($3, ''),
			host = NULLIF($4, ''), port = NULLIF($5, 0), expected_peer_uri = NULLIF($6, ''), admission = $7,
			accepted_boot_id = NULLIF($8, '') WHERE environment_uid = $1`,
			next.UID, encoded.Generation, encoded.IncarnationUID, encoded.Host, encoded.Port,
			encoded.ExpectedPeerURI, runtimeAdmissionName(encoded.Admission), encoded.AcceptedBootID)
	}
	return err
}

func runtimeAdmissionName(admission environmentpb.RuntimeAdmission) string {
	return strings.TrimPrefix(admission.String(), "RUNTIME_ADMISSION_")
}

func scanExistingRuntimeAssignment(ctx context.Context, tx *sql.Tx, uid any, columns *runtimeAssignmentColumns) error {
	err := tx.QueryRowContext(ctx, `SELECT generation, incarnation_uid, host, port, expected_peer_uri, admission, accepted_boot_id
		FROM runtime_assignment WHERE environment_uid = $1 FOR UPDATE`, uid).Scan(
		&columns.generation, &columns.incarnationUID, &columns.host, &columns.port,
		&columns.expectedPeerURI, &columns.admission, &columns.acceptedBootID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func migrateRuntimeAssignments(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `CREATE TABLE runtime_assignment (
		environment_uid uuid PRIMARY KEY REFERENCES sandbox_record(uid) ON DELETE CASCADE,
		generation bigint NOT NULL CHECK (generation >= 0),
		incarnation_uid text,
		host text,
		port integer CHECK (port BETWEEN 1 AND 65535),
		expected_peer_uri text,
		admission text NOT NULL CHECK (admission IN ('UNSPECIFIED', 'OBSERVE_ONLY', 'SERVING', 'DRAINING')),
		accepted_boot_id text,
		CHECK (incarnation_uid IS NOT NULL OR
			(host IS NULL AND port IS NULL AND expected_peer_uri IS NULL AND accepted_boot_id IS NULL))
	)`); err != nil {
		return err
	}

	var after uuid.UUID
	first := true
	for {
		query := `SELECT uid, object FROM sandbox_record ORDER BY uid LIMIT $1 FOR UPDATE`
		args := []any{runtimeAssignmentBackfillBatch}
		if !first {
			query = `SELECT uid, object FROM sandbox_record WHERE uid > $1 ORDER BY uid LIMIT $2 FOR UPDATE`
			args = []any{after, runtimeAssignmentBackfillBatch}
		}
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		type legacyAssignment struct {
			uid        uuid.UUID
			assignment *sandboxapi.RuntimeAssignment
		}
		batch := make([]legacyAssignment, 0, runtimeAssignmentBackfillBatch)
		rowsRead := 0
		for rows.Next() {
			rowsRead++
			var uid uuid.UUID
			var object []byte
			if err := rows.Scan(&uid, &object); err != nil {
				_ = rows.Close()
				return err
			}
			var legacy struct {
				Status struct {
					RuntimeAssignment *sandboxapi.RuntimeAssignment `json:"runtimeAssignment"`
				} `json:"status"`
			}
			if err := json.Unmarshal(object, &legacy); err != nil {
				_ = rows.Close()
				return fmt.Errorf("decode Runtime assignment for Environment %s: %w", uid, err)
			}
			if legacy.Status.RuntimeAssignment != nil {
				batch = append(batch, legacyAssignment{uid: uid, assignment: legacy.Status.RuntimeAssignment})
			}
			after = uid
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, legacy := range batch {
			assignment, err := normalizeRuntimeAssignment(legacy.assignment)
			if err != nil {
				return fmt.Errorf("backfill Runtime assignment for Environment %s: %w", legacy.uid, err)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO runtime_assignment
				(environment_uid, generation, incarnation_uid, host, port, expected_peer_uri, admission, accepted_boot_id)
				VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, 0), NULLIF($6, ''), $7, NULLIF($8, ''))`,
				legacy.uid, assignment.Generation, assignment.IncarnationUID, assignment.Host, assignment.Port,
				assignment.ExpectedPeerURI, runtimeAdmissionName(assignment.Admission), assignment.AcceptedBootID); err != nil {
				return err
			}
		}
		if rowsRead < runtimeAssignmentBackfillBatch {
			break
		}
		if after == uuid.Nil {
			break
		}
		first = false
	}
	return nil
}

// contractRuntimeAssignments requires all JSON readers and writers to be retired.
// Compare both representations under the same lock as removal. Never choose a
// winner on disagreement: the expand release can still repair the row.
func contractRuntimeAssignments(ctx context.Context, tx *sql.Tx) error {
	// Acquire the writer fence before scanning: bridge writers take SELECT
	// FOR UPDATE before modifying either table. Allow plain reads during the scan.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE sandbox_record, runtime_assignment IN EXCLUSIVE MODE`); err != nil {
		return err
	}
	var after *uuid.UUID
	for {
		rows, err := tx.QueryContext(ctx, `SELECT s.uid,s.object,a.generation,a.incarnation_uid,a.host,a.port,a.expected_peer_uri,a.admission,a.accepted_boot_id
 FROM sandbox_record s LEFT JOIN runtime_assignment a ON a.environment_uid=s.uid
 WHERE ($1::uuid IS NULL OR s.uid>$1) ORDER BY s.uid LIMIT $2`, after, runtimeAssignmentBackfillBatch)
		if err != nil {
			return err
		}
		type rewrite struct {
			uid    uuid.UUID
			object []byte
		}
		var updates []rewrite
		count := 0
		for rows.Next() {
			var uid uuid.UUID
			var raw []byte
			var c runtimeAssignmentColumns
			if err := rows.Scan(&uid, &raw, &c.generation, &c.incarnationUID, &c.host, &c.port, &c.expectedPeerURI, &c.admission, &c.acceptedBootID); err != nil {
				_ = rows.Close()
				return err
			}
			clean, err := removeAssignmentJSON(raw, c)
			if err != nil {
				_ = rows.Close()
				return fmt.Errorf("contract Runtime assignment for Environment %s: %w", uid, err)
			}
			if clean != nil {
				updates = append(updates, rewrite{uid, clean})
			}
			after = &uid
			count++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, u := range updates {
			if _, err := tx.ExecContext(ctx, `UPDATE sandbox_record SET object=$2 WHERE uid=$1`, u.uid, u.object); err != nil {
				return err
			}
		}
		if count < runtimeAssignmentBackfillBatch {
			break
		}
	}
	// PostgreSQL's JSON path operators decode unrelated strings, including
	// escaped NUL in bootstrap data. Mask it only for this key-presence check.
	_, err := tx.ExecContext(ctx, `ALTER TABLE sandbox_record
 ADD CONSTRAINT runtime_assignment_only_in_columns CHECK ((replace(object::text, '\u0000', '\u0001')::json #> '{status,runtimeAssignment}') IS NULL)`)
	return err
}

// Preserve unknown fields and escaped NULs, which a jsonb cast would reject.
func removeAssignmentJSON(raw []byte, c runtimeAssignmentColumns) ([]byte, error) {
	var object, status map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	if data := object["status"]; data != nil {
		if err := json.Unmarshal(data, &status); err != nil {
			return nil, err
		}
	}
	data, exists := status["runtimeAssignment"]
	var legacy *sandboxapi.RuntimeAssignment
	if exists {
		if err := json.Unmarshal(data, &legacy); err != nil {
			return nil, err
		}
	}
	typed, err := c.value()
	if err != nil {
		return nil, err
	}
	equal, err := runtimeAssignmentsEqual(legacy, typed)
	if err != nil {
		return nil, err
	}
	if !equal {
		return nil, errors.New("Runtime assignment JSON and columns disagree")
	}
	if !exists {
		return nil, nil
	}
	delete(status, "runtimeAssignment")
	object["status"], err = json.Marshal(status)
	if err != nil {
		return nil, err
	}
	return json.Marshal(object)
}
