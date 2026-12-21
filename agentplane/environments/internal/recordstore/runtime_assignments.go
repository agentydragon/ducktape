package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
)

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
