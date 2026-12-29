package main

import (
	_ "embed"
	"maps"
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const (
	original = "11111111-1111-4111-8111-111111111111"
	current  = "22222222-2222-4222-8222-222222222222"
)

func nested(h sessionpb.Harness) *sessionpb.SessionSpec {
	p := sessionplacement.ForHarness(h, "")
	target := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), "old")
	target = protowire.AppendString(protowire.AppendTag(target, 2, protowire.BytesType), original)
	wire := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), target)
	if hosted := p.GetEnvironmentHosted(); hosted != nil {
		hosted.ProtoReflect().SetUnknown(wire)
	} else {
		p.GetCentralSamplerV1().ProtoReflect().SetUnknown(wire)
	}
	return &sessionpb.SessionSpec{Placement: p}
}

//go:embed schema.sql
var schema string

func TestRetainedCensus(t *testing.T) {
	ctx := t.Context()
	fixture, err := postgres.Start(ctx, postgres.NoMigrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := fixture.Close(); err != nil {
			t.Error(err)
		}
	})
	db := postgres.Open(t, fixture.URL)
	postgres.Exec(t, db, schema)
	encode := func(m proto.Message) []byte {
		t.Helper()
		b, err := proto.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	check := func(mode string, want map[string]int) {
		t.Helper()
		got, err := census(ctx, db, mode)
		if err != nil || !maps.Equal(got, want) {
			t.Fatalf("%s got %v, %v, want %v", mode, got, err, want)
		}
	}
	hosted := nested(sessionpb.Harness_HARNESS_CODEX)
	moved := &sessionpb.SessionSpec{Placement: sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, current), Instructions: "namespace_owner/nested"}
	postgres.Exec(t, db, `INSERT INTO session_record VALUES ('a',$1,now(),$2,$3), ('b',$1,NULL,$3,NULL)`, current, encode(moved), encode(hosted))
	check("session_dispatcher", map[string]int{
		"rows":                               3,
		"spec/closed/hosted/uid":             1,
		"creation_spec/closed/hosted/nested": 1,
		"spec/open/hosted/nested/mismatch":   1,
	})

	central := nested(sessionpb.Harness_HARNESS_CENTRAL_SAMPLER)
	cfg := &sessionconfig.Configuration{Spec: central, Executor: &identitypb.EnvironmentDestination{
		Target: &identitypb.EnvironmentTarget{Namespace: "scope", Name: "old", Uid: original},
		Owner:  &identitypb.ServiceAccount{Namespace: "scope", Name: "old"},
	}}
	postgres.Exec(t, db, "INSERT INTO sampler_conversation VALUES ($1,true),($2,false)", original, current)
	postgres.Exec(t, db, "INSERT INTO sampler_session VALUES (gen_random_uuid()::text,$1,$2)", original, encode(cfg))
	cfg.Executor.Owner.Name = "other"
	postgres.Exec(t, db, "INSERT INTO sampler_session VALUES (gen_random_uuid()::text,$1,$2)", current, encode(cfg))
	cfg.Executor = &identitypb.EnvironmentDestination{Target: &identitypb.EnvironmentTarget{Uid: current}}
	postgres.Exec(t, db, "INSERT INTO sampler_session VALUES (gen_random_uuid()::text,$1,$2)", current, encode(cfg))
	central.Placement.GetCentralSamplerV1().ExecutorEnvironmentUid = original
	postgres.Exec(t, db, "INSERT INTO sampler_session VALUES (gen_random_uuid()::text,$1,$2)", current, encode(cfg))
	cfg.Spec.Placement = sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CENTRAL_SAMPLER, current)
	cfg.Executor.Target.Name = "worker"
	postgres.Exec(t, db, "INSERT INTO sampler_session VALUES (gen_random_uuid()::text,gen_random_uuid(),$1)", encode(cfg))
	check("central_sampler", map[string]int{
		"rows": 5,
		"configuration/missing_conversation/named_executor/central/uid":  1,
		"configuration/stopped/namespace_owner/central/nested":           1,
		"configuration/not_stopped/invalid_executor/central/nested":      1,
		"configuration/not_stopped/uid_executor/central/nested/mismatch": 1,
		"configuration/not_stopped/uid_executor/invalid_placement":       1,
	})

	attached := &sessionpb.Attached{Spec: hosted}
	postgres.Exec(t, db, `INSERT INTO session_history VALUES (gen_random_uuid(),NULL,$1), (gen_random_uuid(),$2,NULL), (gen_random_uuid(),'',$3)`, encode(&historypb.SessionFeedState{Attached: attached}), current, []byte{0xff})
	postgres.Exec(t, db, "INSERT INTO session_history_summary VALUES (gen_random_uuid(),$1),(gen_random_uuid(),$2)", encode(attached), encode(&sessionpb.Attached{HistoricalHarness: sessionpb.Harness_HARNESS_CLAUDE}))
	check("sandbox_service", map[string]int{
		"rows":                      5,
		"feed/all/uid_gap":          2,
		"feed/all/hosted/nested":    1,
		"feed/all/absent":           1,
		"feed/all/decode_error":     1,
		"summary/all/hosted/nested": 1,
		"summary/all/no_placement":  1,
	})

	postgres.Exec(t, db, "INSERT INTO session_history_summary SELECT gen_random_uuid(), NULL FROM generate_series(1,257)")
	if got, err := census(ctx, db, "sandbox_service"); err != nil || got["summary/all/absent"] != 257 || got["rows"] != 262 {
		t.Fatalf("incomplete pagination: %v %v", got, err)
	}
	postgres.Exec(t, db, "DROP TABLE session_history_summary")
	if got, err := census(ctx, db, "sandbox_service"); err == nil || got != nil {
		t.Fatal("published partial feed counts after summary failure")
	}
}
