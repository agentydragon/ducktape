// Package delivery follows Dispatcher subscriptions using the durable Thread change log.
package delivery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	notificationspb "github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/notificationprovider"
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
	ThreadID         string `json:"thread_id"`
	MessageID        string `json:"message_id,omitempty"`
	Number           int64  `json:"change"`
	Revision         int64  `json:"revision,omitempty"`
	LifecycleVersion int64  `json:"lifecycle_version,omitempty"`
	Kind             string `json:"kind"`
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
		version := window.DeliveredVersion
		advance := func() error {
			return q.AdvanceDelivery(ctx, sqlcdb.AdvanceDeliveryParams{SubscriptionID: w.SubscriptionId, ThreadID: thread.ThreadId, AfterChange: cursor, LifecycleVersion: version})
		}
		for cursor < head || version < window.LifecycleVersion {
			// A transition follows its message prefix, before the next revision.
			if version < window.LifecycleVersion {
				event, err := q.DeliveryTransition(ctx, sqlcdb.DeliveryTransitionParams{ThreadID: thread.ThreadId, LifecycleVersion: version + 1, AgentName: w.Identity.GetName(), AgentUID: w.Identity.GetUid()})
				if err != nil {
					return err
				}
				if event.AfterChange <= cursor {
					version++
					if event.AfterChange >= thread.AfterChange {
						kind := "thread_reopened"
						if event.Closed {
							kind = "thread_closed"
						}
						c := change{ThreadID: thread.ThreadId, Number: event.AfterChange, LifecycleVersion: version, Kind: kind}
						if err := p.publish(ctx, w.SubscriptionId, c); err != nil {
							return err
						}
					}
					if err := advance(); err != nil {
						return err
					}
					continue
				}
			}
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
			cursor = row.ChangeNo
			if err := advance(); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

func (p Provider) publish(ctx context.Context, sub string, c change) error {
	key := fmt.Sprintf("thread:%s:%d", c.ThreadID, c.Number)
	if c.LifecycleVersion != 0 {
		key = fmt.Sprintf("thread:%s:lifecycle:%d", c.ThreadID, c.LifecycleVersion)
	} else {
		c.Kind = "message_posted"
		if c.Revision > 1 {
			c.Kind = "message_edited"
		}
	}
	payload, err := json.Marshal(c)
	if err != nil {
		return err
	}
	results, err := p.Client.Deliver(ctx, &pb.DeliverProviderObservationRequest{
		Provider: "threads", SourceEventKey: key,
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
