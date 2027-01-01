package store

import (
	"context"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestProviderDeliveryExpiresWhileWaitingForSubscription(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const session = "expiry-during-fanout"
	s, url := testStoreWithURL(t, 3)
	if _, err := createSession(s, ctx, session, environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	id := pendingSubscription(t, s, session)
	if _, err := s.DecideSubscription(ctx, id, SubscriptionDecision{Accepted: true}, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	appender, pid := connectStore(t, ctx, url)
	gate, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback()
	gatePID := postgres.BackendPID(t, ctx, gate)
	// Model ReportProviderStatus holding a share lock without changing the row.
	if _, err := s.DB.ExecContext(ctx, `UPDATE mailbox_subscription SET expires_at = clock_timestamp() + interval '1 second'
		WHERE subscription_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.ExecContext(ctx, `SELECT FROM mailbox_subscription WHERE subscription_id = $1 FOR SHARE`, id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		event := MailboxEvent{Provider: "github", SourceEventKey: "expired", SubscriptionIDs: []string{id.String()}, Payload: []byte(`{}`)}
		deliveries, err := appender.DeliverProviderObservation(ctx, event, testStoreCaller())
		if err == nil && (len(deliveries) != 1 || deliveries[0].Outcome != dispatcherpb.ProviderDelivery_OUTCOME_EXPIRED) {
			t.Errorf("delivery after expiry: %v", deliveries)
		}
		done <- err
	}()
	postgres.WaitForBlocker(t, ctx, s.DB, pid, gatePID)
	if _, err := gate.ExecContext(ctx, `SELECT pg_sleep_until(expires_at) FROM mailbox_subscription WHERE subscription_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if err := gate.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if mailbox, err := s.GetMailbox(ctx, session, ownerCaller()); err != nil || mailbox.LastCursor != 1 {
		t.Fatalf("late delivery advanced cursor: %v %v", mailbox, err)
	}
}

func TestProviderDeliveryRechecksAfterWaitingForCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const session = "cancel-during-fanout"
	s, url := testStoreWithURL(t, 3)
	if _, err := createSession(s, ctx, session, environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	id := pendingSubscription(t, s, session)
	if _, err := s.DecideSubscription(ctx, id, SubscriptionDecision{Accepted: true}, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	gate, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback()
	gatePID := postgres.BackendPID(t, ctx, gate)
	if err := sessionLock(ctx, s.q.WithTx(gate), session); err != nil {
		t.Fatal(err)
	}
	appender, pid := connectStore(t, ctx, url)
	done := make(chan error, 1)
	go func() {
		deliveries, err := appender.DeliverProviderObservation(ctx, MailboxEvent{Provider: "github", SourceEventKey: "racing", SubscriptionIDs: []string{id.String()}}, testStoreCaller())
		if err == nil && (len(deliveries) != 1 || deliveries[0].Outcome != dispatcherpb.ProviderDelivery_OUTCOME_CANCELLED) {
			t.Errorf("delivery after cancellation: %v", deliveries)
		}
		done <- err
	}()
	// The fanout has resolved this Session, but the cancellation still owns admission.
	postgres.WaitForBlocker(t, ctx, s.DB, pid, gatePID)
	if _, err := gate.ExecContext(ctx, `UPDATE mailbox_subscription SET cancelled_at=statement_timestamp() WHERE subscription_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if err := gate.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if mailbox, err := s.GetMailbox(ctx, session, ownerCaller()); err != nil || mailbox.LastCursor != 1 {
		t.Fatalf("late delivery advanced cursor: %v %v", mailbox, err)
	}
}
