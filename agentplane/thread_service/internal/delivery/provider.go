// Package delivery follows Dispatcher subscriptions using the durable Thread change log.
package delivery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	notificationspb "github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notificationprovider"
	pb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/protobuf/proto"
)

type Provider struct {
	DB     *sql.DB
	Client notificationprovider.Client
}

func (p Provider) Run(ctx context.Context, timeout time.Duration) error {
	return p.Client.Run(ctx, "threads", timeout, p.prepare)
}

// Reading a revision never requires copying Markdown into a mailbox.
type change struct {
	ThreadID  string `json:"thread_id"`
	MessageID string `json:"message_id"`
	Number    int64  `json:"change"`
	Revision  int64  `json:"revision"`
	Kind      string `json:"kind"`
}

func (p Provider) prepare(ctx context.Context, _ string, w *pb.ProviderSubscription) (notificationprovider.Follow, error) {
	src := new(notificationspb.Source)
	if err := proto.Unmarshal(w.SourceSpec, src); err != nil || src.GetThreads() == nil {
		return nil, notificationprovider.ErrDenied
	}
	thread := src.GetThreads()
	var head, cursor int64
	err := p.DB.QueryRowContext(ctx, `SELECT last_change, COALESCE(c.after_change,$5)
FROM thread t LEFT JOIN delivery_cursor c ON c.subscription_id=$1 AND c.thread_id=t.thread_id
WHERE t.thread_id=$2 AND agent_name=$3 AND agent_uid=$4 AND NOT revoked`,
		w.SubscriptionId, thread.ThreadId, w.Identity.GetName(), w.Identity.GetUid(), thread.AfterChange).Scan(&head, &cursor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notificationprovider.ErrDenied
	}
	if err != nil {
		return nil, err
	}
	if cursor < 0 || cursor > head {
		return nil, notificationprovider.ErrDenied
	}
	return func(ctx context.Context) error {
		for cursor < head {
			var c change
			var self bool
			// Recheck membership before each send, including during catch-up. Do not
			// hold a connection over an RPC; overlapping workers use the same event key.
			err := p.DB.QueryRowContext(ctx, `SELECT r.thread_id,r.message_id,r.change_no,r.revision,r.by_agent
FROM revision r JOIN thread t USING(thread_id)
WHERE r.thread_id=$1 AND r.change_no=$2 AND t.agent_name=$3 AND t.agent_uid=$4 AND NOT t.revoked`,
				thread.ThreadId, cursor+1, w.Identity.GetName(), w.Identity.GetUid()).Scan(&c.ThreadID, &c.MessageID, &c.Number, &c.Revision, &self)
			if err != nil {
				return err
			}
			if !self {
				if err := p.publish(ctx, w.SubscriptionId, c); err != nil {
					return err
				}
			}
			_, err = p.DB.ExecContext(ctx, `INSERT INTO delivery_cursor(subscription_id,thread_id,after_change)
VALUES ($1,$2,$3) ON CONFLICT(subscription_id) DO UPDATE SET after_change=EXCLUDED.after_change
WHERE delivery_cursor.after_change<EXCLUDED.after_change`, w.SubscriptionId, c.ThreadID, c.Number)
			if err != nil {
				return err
			}
			cursor = c.Number
		}
		return nil
	}, nil
}

func (p Provider) publish(ctx context.Context, sub string, c change) error {
	c.Kind = "message_posted"
	if c.Revision > 1 {
		c.Kind = "message_edited"
	}
	payload, err := json.Marshal(c)
	if err != nil {
		return err
	}
	results, err := p.Client.Deliver(ctx, &pb.DeliverProviderObservationRequest{
		Provider: "threads", SourceEventKey: fmt.Sprintf("thread:%s:%d", c.ThreadID, c.Number),
		Payload: payload, SubscriptionIds: []string{sub},
	})
	if err != nil {
		return err
	}
	if !notificationprovider.Settled(results[0]) {
		return fmt.Errorf("Thread delivery unsettled: %s", results[0].Outcome)
	}
	return nil
}
