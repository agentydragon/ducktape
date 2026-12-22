package dispatcher

import (
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestSessionActivityReadAndWatch(t *testing.T) {
	store, databaseURL := testStoreWithURL(t, 3)
	ctx := admitted(t)
	hub := sessionWatchHub(t, databaseURL, "session-activity-"+uuid.NewString())
	service := sessionWatchService(store, hub)
	id := uuid.NewString()
	row, err := createSession(store, ctx, id, "test-activity", uuid.NewString(), &sessionpb.SessionSpec{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := store.AcquireActivity(ctx, row.SandboxUID)
	if err != nil {
		t.Fatal(err)
	}
	owner, err = store.BeginActivityEpoch(ctx, owner, true)
	if err != nil {
		t.Fatal(err)
	}
	initial := unknownActivity(row, dispatcherpb.SessionActivity_Unknown_REASON_NOT_YET_OBSERVED)
	watch := startSessionWatch(t, service, ctx, "")
	assertRead := func(t *testing.T, want *dispatcherpb.SessionActivity) {
		t.Helper()
		got, err := service.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: id})
		if err != nil {
			t.Fatal(err)
		}
		listed, err := service.ListSessions(ctx, &dispatcherpb.ListSessionsRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if len(listed.GetSessions()) != 1 {
			t.Fatalf("listed sessions = %v", listed)
		}
		watched := receiveSessionWatchFrame(t, watch).GetSession()
		for _, session := range []*dispatcherpb.Session{got.GetSession(), listed.GetSessions()[0], watched} {
			if want.GetObserved() == nil {
				if session.Status.HarnessReady != nil {
					t.Fatalf("unknown activity supplied readiness: %v", session.Status)
				}
			} else if !session.Status.GetHarnessReady() {
				t.Fatalf("attached Session missing readiness: %v", session.Status)
			}
			if !proto.Equal(session.GetStatus().GetActivity(), want) {
				t.Fatalf("activity = %v, want %v", session.GetStatus().GetActivity(), want)
			}
		}
	}
	assertRead(t, initial)
	receiveCaughtUp(t, watch)
	observed := &dispatcherpb.SessionActivity{
		RecordedAt: timestamppb.New(time.Now()),
		Kind: &dispatcherpb.SessionActivity_Observed{Observed: &harnesshostpb.Session{
			SessionId: id, ActiveTurnId: uuid.NewString(), PendingCommands: 2,
			Host: &harnesshostpb.Session_EnvironmentHosted{EnvironmentHosted: &harnesshostpb.EnvironmentHostedSession{
				Harness: &harnesshostpb.HarnessAttachment{State: harnesshostpb.HarnessAttachment_STATE_ATTACHED},
			}},
		}},
	}
	observedBytes, err := proto.Marshal(observed)
	if err != nil {
		t.Fatal(err)
	}
	// A rolling deployment can store fields this binary does not yet know.
	observedBytes = append(observedBytes, 0xa0, 0x06, 0x01)
	if err := proto.Unmarshal(observedBytes, observed); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		bytes []byte
		want  *dispatcherpb.SessionActivity
	}{
		{"observed with unknown fields", observedBytes, observed},
		{"malformed", []byte{0xff}, unknownActivity(row, dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST)},
		{"future variant", []byte{0xa2, 0x06, 0x00}, unknownActivity(row, dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST)},
		{"empty protobuf", []byte{}, unknownActivity(row, dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST)},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if _, err := store.DB.ExecContext(ctx, "UPDATE session SET activity=$2,activity_epoch=$3 WHERE session_id=$1", id, test.bytes, owner.Epoch); err != nil {
				t.Fatal(err)
			}
			assertRead(t, test.want)
		})
	}
}
