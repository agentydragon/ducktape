package store

import (
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Only Executions that started count, and of those the latest per Identity incarnation and `name` argument, in the
// groups and Action asked about.
func TestLastExecutionStartsAreTheLatestStartedPerIdentityAndName(t *testing.T) {
	f := newFixture(t)
	submit := func(owner Owner, key, group, action, name string) ActionRequest {
		body := input(key)
		body.Action = ActionIdentity{Group: group, Name: action}
		body.Arguments = json.RawMessage(`{"name": "` + name + `"}`)
		return f.decide(t, f.submitInput(t, owner, body, Admission{RequestID: uuid.New()}), VerdictAllow)
	}
	start := func(owner Owner, key, group, action, name string) time.Time {
		allowed := submit(owner, key, group, action, name)
		f.claim(t, allowed.ID)
		f.markRunning(t, allowed.ID)
		return *f.get(t, allowed.ID).Execution.StartedAt
	}
	start(identityCaller, "test-first", "test-boxes", "test-exec", "test-box")
	latest := start(identityCaller, "test-second", "test-boxes", "test-exec", "test-box")
	successors := start(successor, "test-successor", "test-boxes", "test-exec", "test-box")
	submit(identityCaller, "test-unstarted", "test-boxes", "test-exec", "test-unstarted-box")
	start(identityCaller, "test-other-action", "test-boxes", "test-create", "test-other-box")
	start(identityCaller, "test-other-group", "test-other-group", "test-exec", "test-box")
	start(caller, "test-account", "test-boxes", "test-exec", "test-box")

	starts, err := f.LastExecutionStarts(t.Context(), []string{"test-boxes"}, "test-exec")
	if err != nil {
		t.Fatal(err)
	}
	want := map[NamedStart]time.Time{
		{Group: "test-boxes", IdentityUID: identityCaller.Identity.UID, Name: "test-box"}: latest,
		{Group: "test-boxes", IdentityUID: successor.Identity.UID, Name: "test-box"}:      successors,
	}
	if !maps.EqualFunc(starts, want, time.Time.Equal) {
		t.Errorf("LastExecutionStarts() = %v, want %v", starts, want)
	}
}
