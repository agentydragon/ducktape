// Package delivery follows Dispatcher subscriptions using the durable Thread change log.
package delivery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notificationprovider"
	notificationspb "github.com/agentydragon/ducktape/agentplane/notifications/api/notificationspb"
	pb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/thread_service/internal/sqlcdb"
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
	q := sqlcdb.New(p.DB)
	window, err := q.DeliveryWindow(ctx, sqlcdb.DeliveryWindowParams{
		SubscriptionID: w.SubscriptionId, ThreadID: thread.ThreadId, AgentName: w.Identity.GetName(), AgentUID: w.Identity.GetUid(), StartChange: thread.AfterChange,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notificationprovider.ErrDenied
	}
	if err != nil {
		return nil, err
	}
	cursor, head := window.AfterChange, window.LastChange
	if cursor < 0 || cursor > head {
		return nil, notificationprovider.ErrDenied
	}
	return func(ctx context.Context) error {
		for cursor < head {
			// Recheck membership before each send, including during catch-up. Do not
			// hold a connection over an RPC; overlapping workers use the same event key.
			row, err := q.DeliveryChange(ctx, sqlcdb.DeliveryChangeParams{
				ThreadID: thread.ThreadId, ChangeNo: cursor + 1, AgentName: w.Identity.GetName(), AgentUID: w.Identity.GetUid(),
			})
			if err != nil {
				return err
			}
			if !row.ByAgent {
				c := change{ThreadID: row.ThreadID, MessageID: row.MessageID, Number: row.ChangeNo, Revision: row.Revision}
				if err := p.publish(ctx, w.SubscriptionId, c); err != nil {
					return err
				}
			}
			if err := q.AdvanceDelivery(ctx, sqlcdb.AdvanceDeliveryParams{
				SubscriptionID: w.SubscriptionId, ThreadID: row.ThreadID, AfterChange: row.ChangeNo,
			}); err != nil {
				return err
			}
			cursor = row.ChangeNo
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
