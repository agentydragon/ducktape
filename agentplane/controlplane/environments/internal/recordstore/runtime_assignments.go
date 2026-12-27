package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
)

type runtimeAssignmentColumns sqlcdb.ReadEnvironmentsRow

func optionalText(x *string) string {
	if x != nil {
		return *x
	}
	return ""
}

func (c runtimeAssignmentColumns) value() (*environmentapi.RuntimeAssignment, error) {
	if !c.Generation.Valid {
		return nil, nil
	}
	if c.Admission == nil {
		return nil, errors.New("typed Runtime assignment has no admission")
	}
	admissionValue, ok := environmentpb.RuntimeAdmission_value["RUNTIME_ADMISSION_"+*c.Admission]
	if !ok {
		return nil, fmt.Errorf("typed Runtime assignment has unknown admission %q", *c.Admission)
	}
	assignment := &environmentapi.RuntimeAssignment{
		Generation:      c.Generation.Int64,
		IncarnationUID:  optionalText(c.IncarnationUID),
		Host:            optionalText(c.Host),
		Port:            c.Port.Int32,
		ExpectedPeerURI: optionalText(c.ExpectedPeerURI),
		Admission:       environmentpb.RuntimeAdmission(admissionValue),
		AcceptedBootID:  optionalText(c.AcceptedBootID),
	}
	return normalizeRuntimeAssignment(assignment)
}

// normalizeRuntimeAssignment applies the legacy fixed-port default and the durable withdrawal shape.
func normalizeRuntimeAssignment(assignment *environmentapi.RuntimeAssignment) (*environmentapi.RuntimeAssignment, error) {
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
			copy.Port = environmentapi.EnvironmentRuntimeServicePort
		}
		if copy.Port < 1 || copy.Port > 65535 {
			return nil, fmt.Errorf("Runtime assignment port %d is outside the TCP port range", copy.Port)
		}
	}
	return &copy, nil
}

func runtimeAssignmentsEqual(a, b *environmentapi.RuntimeAssignment) (bool, error) {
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

func (s *Store) syncRuntimeAssignment(ctx context.Context, q *sqlcdb.Queries, current, next *environmentapi.Environment) error {
	stored := current.Status.RuntimeAssignment
	desired := next.Status.RuntimeAssignment
	if desired == nil && stored != nil {
		if stored.IncarnationUID == "" {
			desired = stored
		} else {
			if stored.Generation == int64(^uint64(0)>>1) {
				return errors.New("Runtime assignment generation cannot advance after withdrawal")
			}
			desired = &environmentapi.RuntimeAssignment{Generation: stored.Generation + 1}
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
		err = q.InsertAssignment(ctx, sqlcdb.InsertAssignmentParams{
			EnvironmentUID:  string(next.UID),
			Generation:      encoded.Generation,
			IncarnationUID:  string(encoded.IncarnationUID),
			Host:            encoded.Host,
			Port:            int32(encoded.Port),
			ExpectedPeerURI: encoded.ExpectedPeerURI,
			Admission:       runtimeAdmissionName(encoded.Admission),
			AcceptedBootID:  string(encoded.AcceptedBootID),
		})
	} else {
		err = q.UpdateAssignment(ctx, sqlcdb.UpdateAssignmentParams{
			EnvironmentUID:  string(next.UID),
			Generation:      encoded.Generation,
			IncarnationUID:  string(encoded.IncarnationUID),
			Host:            encoded.Host,
			Port:            int32(encoded.Port),
			ExpectedPeerURI: encoded.ExpectedPeerURI,
			Admission:       runtimeAdmissionName(encoded.Admission),
			AcceptedBootID:  string(encoded.AcceptedBootID),
		})
	}
	return err
}

func runtimeAdmissionName(admission environmentpb.RuntimeAdmission) string {
	return strings.TrimPrefix(admission.String(), "RUNTIME_ADMISSION_")
}

func scanExistingRuntimeAssignment(ctx context.Context, q *sqlcdb.Queries, uid string, columns *runtimeAssignmentColumns) error {
	row, err := q.LockAssignment(ctx, uid)
	if err == nil {
		*columns = runtimeAssignmentColumns{Generation: sql.NullInt64{Int64: row.Generation, Valid: true}, IncarnationUID: row.IncarnationUID, Host: row.Host, Port: row.Port, ExpectedPeerURI: row.ExpectedPeerURI, Admission: &row.Admission, AcceptedBootID: row.AcceptedBootID}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
