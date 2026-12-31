package sessionstore

import (
	"errors"
	"testing"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/lib/pq"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestCommandAdmissionRowServesCurrentResponseWithoutJournal(t *testing.T) {
	store, session, _ := claimedSession(t)
	command := &commandpb.Command{
		CommandId: "indexed-admission",
		Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "keep the original response"}},
	}
	wantAdmission, err := store.Admit(t.Context(), session.ID, command, session.OwnerKey, nil)
	if err != nil {
		t.Fatal(err)
	}

	const failureReason = "provider execution failed"
	result, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_command SET outcome=$3,failure_reason=$4
		WHERE session_id=$1 AND id=$2`, session.ID, command.GetCommandId(),
		int32(samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED), failureReason)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		t.Fatalf("updated command rows=%d err=%v", count, err)
	}

	// Make any accidental journal lookup fail. The command row still has the stable response
	// metadata and the latest outcome/failure state.
	postgres.Exec(t, store.DB(), `ALTER TABLE sampler_event RENAME TO sampler_event_unavailable`)
	postgres.Exec(t, store.DB(), `ALTER TABLE sampler_event_block RENAME TO sampler_event_block_unavailable`)

	got, err := store.GetCommand(t.Context(), session.ID, command.GetCommandId())
	if err != nil || !proto.Equal(got.Admission, wantAdmission) {
		t.Fatalf("indexed GetCommand admission=%v err=%v", got, err)
	}
	if got.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED || got.FailureReason != failureReason {
		t.Fatalf("GetCommand outcome=%v failure=%q", got.Outcome, got.FailureReason)
	}

	gotAdmission, err := store.Admit(t.Context(), session.ID, command, session.OwnerKey, nil)
	if err != nil || !proto.Equal(gotAdmission, wantAdmission) {
		t.Fatalf("indexed admission replay=%v err=%v", gotAdmission, err)
	}
	// Another encoding of the same command, as another release may store it, repeats command_id.
	wire, err := proto.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	wire = protowire.AppendString(protowire.AppendTag(wire, 1, protowire.BytesType), command.GetCommandId())
	postgres.Exec(t, store.DB(), `UPDATE sampler_command SET payload=$3 WHERE session_id=$1 AND id=$2`, session.ID, command.GetCommandId(), wire)
	if gotAdmission, err := store.Admit(t.Context(), session.ID, command, session.OwnerKey, nil); err != nil || !proto.Equal(gotAdmission, wantAdmission) {
		t.Fatalf("replay of a command stored in another encoding=%v err=%v", gotAdmission, err)
	}
	changed := &commandpb.Command{
		CommandId: command.GetCommandId(),
		Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "different payload"}},
	}
	if _, err := store.Admit(t.Context(), session.ID, changed, session.OwnerKey, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed duplicate payload error=%v, want ErrConflict", err)
	}
	if _, err := store.Admit(t.Context(), session.ID, command, "other-owner", nil); !errors.Is(err, ErrForbidden) {
		t.Fatalf("other owner duplicate error=%v, want ErrForbidden", err)
	}
}

func TestCommandAdmissionConstraints(t *testing.T) {
	store, session, _ := claimedSession(t)
	command := &commandpb.Command{
		CommandId: "required-admission",
		Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "input"}},
	}
	if _, err := store.Admit(t.Context(), session.ID, command, session.OwnerKey, nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		set  string
		code pq.ErrorCode
	}{
		{"admission_origin_source_id=NULL", "23502"},
		{"admission_event_at_seconds=NULL", "23502"},
		{"admission_event_at_nanos=NULL", "23502"},
		{"admission=0", "23514"},
		{"admission_origin_source_id=''", "23514"},
		{"admission_event_at_seconds=-62135596801", "23514"},
		{"admission_event_at_seconds=253402300800", "23514"},
		{"admission_event_at_nanos=-1", "23514"},
		{"admission_event_at_nanos=1000000000", "23514"},
	} {
		t.Run(tc.set, func(t *testing.T) {
			_, err := store.DB().ExecContext(t.Context(), "UPDATE sampler_command SET "+tc.set+" WHERE session_id=$1 AND id=$2", session.ID, command.CommandId)
			var constraint *pq.Error
			if !errors.As(err, &constraint) || constraint.Code != tc.code {
				t.Fatalf("update error = %v, want SQLSTATE %s", err, tc.code)
			}
		})
	}
}
