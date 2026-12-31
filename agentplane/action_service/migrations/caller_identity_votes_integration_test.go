package migrations

import (
	"database/sql"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var testBackgroundOptions = background.Options{
	Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 40,
}

// Pages of one Decision, so a pass crosses every fixture row.
var pagedCallerIdentityVotes = background.Set{
	Table:      Background.Table,
	Migrations: []background.Migration{background.New("caller_identity_votes", callerIdentityVotes(1))},
}

// decidedRequest stores a finished Identity request with its Decision, Execution and one event. A nil evidence is a
// Decision without policy evidence, such as an operator's.
func decidedRequest(t *testing.T, db *sql.DB, id, provider string, evidence *action_servicepb.PolicyEvidence) {
	t.Helper()
	var encoded []byte
	if evidence != nil {
		var err error
		if encoded, err = proto.Marshal(evidence); err != nil {
			t.Fatal(err)
		}
	}
	postgres.Exec(t, db, `INSERT INTO action_request (id, idempotency_key, arguments, state, version, created_at, updated_at,
		title, caller_identity_uid, action_group, action_name)
		VALUES ($1::uuid, $1::text, '{}', 'succeeded', 1, now(), now(), 'fixture', 'fixture-identity-uid', 'fixture-group', 'fixture-action')`, id)
	postgres.Exec(t, db, `INSERT INTO action_decision (id, request_id, verdict, provider, idempotency_key, decided_at,
		policy_evidence_proto) VALUES (gen_random_uuid(), $1::uuid, 'allow', $2, $1::text, now(), $3)`, id, provider, encoded)
	postgres.Exec(t, db, `INSERT INTO action_execution (id, request_id, state, created_at)
		VALUES (gen_random_uuid(), $1, 'succeeded', now())`, id)
	postgres.Exec(t, db, `INSERT INTO action_event (request_id, sequence, state, at) VALUES ($1, 1, 'succeeded', now())`, id)
}

func matched(kind action_servicepb.PolicyKind) *action_servicepb.PolicyEvidence {
	return &action_servicepb.PolicyEvidence{Matched: &action_servicepb.MatchedPolicy{
		Namespace: "fixture-namespace", PolicySet: "fixture-set", Source: action_servicepb.PolicySource_POLICY_SOURCE_RULES, Type: kind,
	}}
}

func TestCallerIdentityVotesDeleteOnlyTheRequestsTheyApproved(t *testing.T) {
	db := cloneDatabase(t)
	provider, err := Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 43); err != nil {
		t.Fatal(err)
	}
	const (
		callerVote   = "00000000-0000-4000-8000-000000000001"
		listedVote   = "00000000-0000-4000-8000-000000000002"
		operator     = "00000000-0000-4000-8000-000000000003"
		secondCaller = "00000000-0000-4000-8000-000000000004"
	)
	decidedRequest(t, db, callerVote, "action_policy_set", matched(action_servicepb.PolicyKind_POLICY_KIND_CALLER_IDENTITY))
	decidedRequest(t, db, listedVote, "action_policy_set", matched(action_servicepb.PolicyKind_POLICY_KIND_EXACT_ACTIONS))
	decidedRequest(t, db, operator, "human_operator", nil)
	decidedRequest(t, db, secondCaller, "action_policy_set", matched(action_servicepb.PolicyKind_POLICY_KIND_CALLER_IDENTITY))

	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := pagedCallerIdentityVotes.RequireFinished("caller_identity_votes", testBackgroundOptions)(t.Context(), db); err != nil {
		t.Fatal(err)
	}

	for _, table := range []string{"action_request", "action_decision", "action_execution", "action_event"} {
		column := "request_id"
		if table == "action_request" {
			column = "id"
		}
		if got := postgres.Count(t, db, `SELECT count(*) FROM `+table+` WHERE `+column+` IN ($1, $2)`, callerVote, secondCaller); got != 0 {
			t.Errorf("%s keeps %d rows of caller-identity requests", table, got)
		}
		if got := postgres.Count(t, db, `SELECT count(*) FROM `+table+` WHERE `+column+` IN ($1, $2)`, listedVote, operator); got != 2 {
			t.Errorf("%s keeps %d rows of the other requests, want 2", table, got)
		}
	}
	if got := postgres.Count(t, db, `SELECT rows_done FROM `+Background.Table+` WHERE name = 'caller_identity_votes'`); got != 2 {
		t.Errorf("rows_done = %d, want 2", got)
	}
}
