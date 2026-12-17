package service

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestReportsFenceReplacementsAndExpireIndependently(t *testing.T) {
	objects := readerWithObjects(t)
	s := &Service{records: objects.rows, reportTiming: recordstore.DefaultReportTiming()}
	ctx := t.Context()
	now := time.Now()
	report := func(id string, generation uint64, boot string) *environmentpb.RuntimeReport {
		return &environmentpb.RuntimeReport{ReplicaId: id, StreamGeneration: generation, Synchronized: true, Observations: []*environmentpb.RuntimeObservation{
			{EnvironmentUid: "env", AssignmentGeneration: 2, State: environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_CONNECTED, ConnectionGeneration: 1, IncarnationUid: "pod", BootId: boot, Endpoint: "host:42", PeerUri: "peer", LastContact: timestamppb.New(now)},
		}}
	}
	diagnostics := func() []*environmentpb.RuntimeComparison {
		a := &environmentpb.RuntimeAssignment{EnvironmentUid: "env", Generation: 2, IncarnationUid: "pod", Host: "host", Port: 42, ExpectedPeerUri: "peer", AcceptedBootId: "boot", Admission: environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING}
		if _, err := s.compareReports(ctx, []*environmentpb.RuntimeAssignment{a}); err != nil {
			t.Fatal(err)
		}
		return a.Comparisons
	}
	if len(diagnostics()) != 0 {
		t.Fatal("unexpected observations before registration")
	}
	for _, state := range []environmentpb.RuntimeConnectionState{environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_UNSPECIFIED, 999} {
		invalid := report("a", 1, "boot")
		invalid.Observations[0].State = state
		if _, _, err := indexReport(invalid); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid state %v: %v", state, err)
		}
	}
	write := func(id string, generation uint64, first bool, boot string, want bool) {
		t.Helper()
		data, err := proto.Marshal(report(id, generation, boot))
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := objects.rows.WriteReport(ctx, id, generation, first, data, s.reportTiming); err != nil || ok != want {
			t.Fatalf("write %s generation %d: %v, %v", id, generation, ok, err)
		}
	}
	write("a", 1, true, "old", true)
	write("a", 2, true, "boot", true)
	if err := objects.rows.DisconnectReport(ctx, "a", 1); err != nil {
		t.Fatal(err)
	}
	write("a", 1, false, "old", false)
	write("a", 1, true, "old", false)
	write("b", 1, true, "other", true)
	if got := diagnostics(); len(got) != 2 || got[0].Diagnostic != environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_CONNECTED || got[1].Diagnostic != environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_BOOT_MISMATCH {
		t.Fatalf("disagreement: %v", got)
	}
	if err := objects.rows.DisconnectReport(ctx, "a", 2); err != nil {
		t.Fatal(err)
	}
	if got := diagnostics(); got[0].Diagnostic != environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_STALE_REPORT || got[1].Diagnostic != environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_BOOT_MISMATCH {
		t.Fatalf("after disconnect: %v", got)
	}
	write("c", 1, true, "boot", true)
	if _, err := objects.db.ExecContext(ctx, "UPDATE runtime_report SET received_at=now()-interval '1 minute' WHERE replica_id='c'"); err != nil {
		t.Fatal(err)
	}
	write("c", 1, false, "boot", false)
	if got := diagnostics(); got[2].Diagnostic != environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_STALE_REPORT {
		t.Fatalf("timeout: %v", got)
	}
}
