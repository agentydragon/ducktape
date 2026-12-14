package historyexport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"k8s.io/client-go/util/workqueue"
)

// Snapshot is the Session description and event cursor read from the same durable sampler row.
// Keeping the cursor beside the description prevents an export from announcing newer metadata
// than the event prefix it is prepared to send.
type Snapshot struct {
	Description *sampleradminpb.GetSessionResponse
	SourceID    string
	Cursor      uint64
}

type samplerJournal interface {
	ExportSnapshot(context.Context, string) (Snapshot, error)
	CurrentCursor(context.Context, string) (uint64, error)
}

// Outbox is the sampler's narrow durable boundary for exporting History.
type Outbox interface {
	samplerJournal
	Events(context.Context, string, uint64, int) ([]*eventlogpb.EventEntry, error)
	Checkpoint(context.Context, string, string) (*uint64, error)
	CommitCheckpoint(context.Context, string, string, uint64) error
	AcknowledgeHTTPBodies(context.Context, string, string, uint64) error
	PendingSessionIDs(context.Context, string, string, int) ([]string, error)
}

// dialHistory connects with the sampler's own credential; each push delegates to the Identity the
// Session executes as.
func dialHistory(target, tokenFile string, tls *peertls.ClientTLS, timeout time.Duration) (*grpc.ClientConn, error) {
	return workloadgrpc.DialDelegated(target, tokenFile, timeout, tls, workloadgrpc.ClientInterceptors{})
}

// pushContext delegates one Session's push to the exact Identity recorded at admission.
func pushContext(ctx context.Context, session *sessionpb.Attached) (context.Context, error) {
	identity := session.GetExecutionIdentity()
	if identity == nil || identity.GetName() == "" || identity.GetUid() == "" {
		return nil, errors.New("History export Session has no execution Identity")
	}
	return workloadgrpc.WithDelegation(ctx, &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: identity},
		Provenance:      &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: session.GetSessionId()}},
	})
}

const (
	exportConcurrency = 8
	exportListPage    = 256
	exportRetryBase   = time.Second
	exportRetryMax    = 5 * time.Minute
)

// Paging controls journal reads and the scheduling quantum independently.
type Paging struct {
	PageEntries         int
	PagesPerTurn        int
	Timeout             time.Duration
	PendingScanInterval time.Duration
}

func (p Paging) timeout() time.Duration {
	if p.Timeout <= 0 {
		return 30 * time.Second
	}
	return p.Timeout
}

func ExportSession(ctx context.Context, outbox Outbox, sessionID, target, tokenFile string, tls *peertls.ClientTLS, paging Paging) error {
	history, err := dialHistory(target, tokenFile, tls, paging.timeout())
	if err != nil {
		return err
	}
	defer history.Close()
	_, err = exportSession(ctx, outbox, sessionID, target, history, paging)
	return err
}

// exportSession sends at most one scheduling quantum and reports whether History has caught up.
func exportSession(ctx context.Context, outbox Outbox, sessionID, target string, history *grpc.ClientConn, paging Paging) (bool, error) {
	pages := 0
	for refresh := 0; refresh < paging.PagesPerTurn; refresh++ {
		session, err := outbox.ExportSnapshot(ctx, sessionID)
		if err != nil {
			return false, err
		}
		callCtx, cancel := context.WithTimeout(ctx, paging.timeout())
		err = func() error {
			call, first, err := announceSampler(callCtx, history, session)
			if err != nil {
				return err
			}
			if err := checkExportAcknowledgement(callCtx, outbox, sessionID, target, first, 0, session.Cursor); err != nil {
				return err
			}
			acknowledged, sent := first.GetCursor(), first.GetCursor()
			for acknowledged < session.Cursor && pages < paging.PagesPerTurn {
				entries, err := outbox.Events(callCtx, sessionID, sent, min(paging.PageEntries, int(session.Cursor-sent)))
				if err != nil {
					return err
				}
				if len(entries) == 0 {
					return errors.New("sampler journal missing committed evidence")
				}
				if !first.GetHttpBodyHandoff() {
					for _, entry := range entries {
						if len(entry.GetEvent().GetBoundaryRecord().GetHttpBodySha256()) != 0 {
							return errors.New("History does not support HTTP body handoff")
						}
					}
				}
				through := entries[len(entries)-1].GetCursor()
				tasks, pageCtx := errgroup.WithContext(callCtx)
				// A reader failure must also interrupt a sender blocked in gRPC flow control.
				tasks.Go(func() error {
					err := sendExportPage(call, entries, first.GetBatchLimits())
					if err != nil {
						cancel()
					}
					return err
				})
				next := acknowledged
				tasks.Go(func() error {
					var err error
					next, err = acknowledgeExportPage(pageCtx, outbox, sessionID, target, call, acknowledged, through, session.Cursor)
					if err != nil {
						cancel()
					}
					return err
				})
				if err := tasks.Wait(); err != nil {
					return err
				}
				// ACKs cover the Session, including another exporter's commits. The
				// entries carried by this stream must still be consecutive.
				acknowledged, sent = next, through
				pages++
			}
			if err := call.CloseSend(); err != nil {
				return err
			}
			// Half-close and read through EOF to let History commit the announced metadata snapshot.
			for {
				ack, err := call.Recv()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					return err
				}
				if err := checkExportAcknowledgement(callCtx, outbox, sessionID, target, ack, acknowledged, session.Cursor); err != nil {
					return err
				}
				acknowledged = ack.GetCursor()
			}
			// A data ACK can precede the announced metadata's commit. Only a
			// covered snapshot and successful RPC completion advance the durable
			// completion checkpoint; a partial quantum stays pending locally.
			if acknowledged >= session.Cursor {
				return outbox.CommitCheckpoint(callCtx, sessionID, target, session.Cursor)
			}
			return nil
		}()
		cancel()
		if err != nil {
			return false, err
		}
		current, err := outbox.CurrentCursor(ctx, sessionID)
		if err != nil {
			return false, err
		}
		checkpoint, err := outbox.Checkpoint(ctx, sessionID, target)
		if err != nil {
			return false, err
		}
		caughtUp := checkpoint != nil && *checkpoint == current && session.Cursor == current
		if caughtUp || pages == paging.PagesPerTurn {
			return caughtUp, nil
		}
	}
	return false, nil
}

func sendExportPage(call grpc.BidiStreamingClient[ingresspb.PushFrame, ingresspb.Acknowledgement], entries []*eventlogpb.EventEntry, limits *ingresspb.BatchLimits) error {
	if limits == nil {
		return sendIndividualEntries(call, entries)
	}
	if limits.MaxEntries == 0 || limits.MaxEntryBytes == 0 {
		return errors.New("History advertised empty batch limits")
	}
	for len(entries) > 0 {
		n, size := 0, 0
		for n < len(entries) && n < int(limits.MaxEntries) {
			size += proto.Size(entries[n])
			if size > int(limits.MaxEntryBytes) {
				break
			}
			n++
		}
		if n == 0 {
			// Keep the original wire envelope for entries near the gRPC size limit.
			if err := sendIndividualEntries(call, entries[:1]); err != nil {
				return err
			}
			n = 1
		} else {
			batch := &ingresspb.EventBatch{Entries: entries[:n]}
			if err := call.Send(&ingresspb.PushFrame{Frame: &ingresspb.PushFrame_Batch{Batch: batch}}); err != nil {
				return err
			}
		}
		entries = entries[n:]
	}
	return nil
}

func sendIndividualEntries(call grpc.BidiStreamingClient[ingresspb.PushFrame, ingresspb.Acknowledgement], entries []*eventlogpb.EventEntry) error {
	for _, entry := range entries {
		if err := call.Send(&ingresspb.PushFrame{Frame: &ingresspb.PushFrame_Entry{Entry: entry}}); err != nil {
			return err
		}
	}
	return call.Send(&ingresspb.PushFrame{Frame: &ingresspb.PushFrame_Heartbeat{Heartbeat: &ingresspb.Heartbeat{}}})
}

func acknowledgeExportPage(ctx context.Context, outbox Outbox, sessionID, target string, call grpc.BidiStreamingClient[ingresspb.PushFrame, ingresspb.Acknowledgement], after, through, journalCursor uint64) (uint64, error) {
	for after < through {
		ack, err := call.Recv()
		if err != nil {
			return 0, fmt.Errorf("History batch acknowledgement: %w", err)
		}
		if err := checkExportAcknowledgement(ctx, outbox, sessionID, target, ack, after, journalCursor); err != nil {
			return 0, err
		}
		after = ack.GetCursor()
	}
	return after, nil
}

func announceSampler(ctx context.Context, history grpc.ClientConnInterface, session Snapshot) (grpc.BidiStreamingClient[ingresspb.PushFrame, ingresspb.Acknowledgement], *ingresspb.Acknowledgement, error) {
	pushCtx, err := pushContext(ctx, session.Description.GetAttached())
	if err != nil {
		return nil, nil, err
	}
	call, err := ingresspb.NewSessionJournalIngressClient(history).Push(pushCtx)
	if err != nil {
		return nil, nil, err
	}
	announcement := &ingresspb.SamplerAnnouncement{Session: session.Description.GetAttached(), Executor: session.Description.GetExecutor()}
	// An early rejection can close the send side before the announcement.
	// gRPC reports EOF on Send and delivers the server's status on Recv.
	if err := call.Send(&ingresspb.PushFrame{Frame: &ingresspb.PushFrame_SamplerAnnounce{SamplerAnnounce: announcement}}); err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, err
	}
	first, err := call.Recv()
	if err != nil {
		return nil, nil, fmt.Errorf("History initial acknowledgement: %w", err)
	}
	return call, first, nil
}

func validateAcknowledgement(ctx context.Context, journal samplerJournal, sessionID string, ack *ingresspb.Acknowledgement, previous, journalCursor uint64) error {
	if ack.GetSealed() || ack.GetCursor() < previous {
		return errors.New("History acknowledgement conflicts with sampler journal")
	}
	if ack.GetCursor() > journalCursor {
		// Another copier can export commits newer than this call's snapshot.
		current, err := journal.CurrentCursor(ctx, sessionID)
		if err != nil {
			return err
		}
		if ack.GetCursor() > current {
			return errors.New("History acknowledgement exceeds sampler journal")
		}
	}
	return nil
}

func checkExportAcknowledgement(ctx context.Context, outbox Outbox, sessionID, target string, ack *ingresspb.Acknowledgement, previous, journalCursor uint64) error {
	if err := validateAcknowledgement(ctx, outbox, sessionID, ack, previous, journalCursor); err != nil {
		return err
	}
	// Only a receiver that commits a retention decision together with the
	// cursor can release the body. The initial ACK also covers lost replies.
	if ack.GetHttpBodyHandoff() && ack.GetCursor() > previous {
		return outbox.AcknowledgeHTTPBodies(ctx, sessionID, target, ack.GetCursor())
	}
	return nil
}

// exportQueue schedules Sessions with pending outbox entries. One worker at a
// time exports a Session; one that exhausts its quantum goes to the back of
// the queue, and one that fails waits out a per-Session exponential backoff
// that resets on success.
type exportQueue struct {
	queue  workqueue.TypedRateLimitingInterface[string]
	export func(ctx context.Context, sessionID string) (caughtUp bool, err error)
	// scanBackoff spaces pending-Session scans after a failed one; success resets it.
	scanBackoff workqueue.TypedRateLimiter[string]
}

func newExportQueue(config workqueue.TypedRateLimitingQueueConfig[string], export func(context.Context, string) (bool, error)) *exportQueue {
	return &exportQueue{
		queue:       workqueue.NewTypedRateLimitingQueueWithConfig(workqueue.NewTypedItemExponentialFailureRateLimiter[string](exportRetryBase, exportRetryMax), config),
		export:      export,
		scanBackoff: workqueue.NewTypedItemExponentialFailureRateLimiter[string](exportRetryBase, exportRetryMax),
	}
}

// scanPending enqueues pending Sessions after each outbox change and optional periodic rescan until
// ctx ends. A failed scan (a DB timeout or failover) is retried after a backoff rather than ending
// the export loop.
func (q *exportQueue) scanPending(ctx context.Context, outbox Outbox, target string, changed <-chan struct{}, rescan <-chan time.Time) error {
	const scanKey = "pending-scan"
	for {
		wake := changed
		rescanWake := rescan
		var retry <-chan time.Time
		if err := q.enqueuePending(ctx, outbox, target); err == nil {
			q.scanBackoff.Forget(scanKey)
		} else if ctx.Err() == nil {
			delay := q.scanBackoff.When(scanKey)
			slog.Warn("History export pending-Session scan failed; retrying", "target", target, "error", err, "retry_in", delay)
			wake, rescanWake, retry = nil, nil, time.After(delay)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-rescanWake:
		case <-retry:
		}
	}
}

func (q *exportQueue) enqueuePending(ctx context.Context, outbox Outbox, target string) error {
	after := ""
	for {
		ids, err := outbox.PendingSessionIDs(ctx, target, after, exportListPage)
		if err != nil {
			return err
		}
		for _, id := range ids {
			// Add would cut a failing Session's backoff short; its AddRateLimited already holds it.
			if q.queue.NumRequeues(id) == 0 {
				q.queue.Add(id)
			}
		}
		if len(ids) < exportListPage {
			return nil
		}
		after = ids[len(ids)-1]
	}
}

// processNext exports one queued Session; it returns false once the queue shuts down.
func (q *exportQueue) processNext(ctx context.Context) bool {
	id, shutdown := q.queue.Get()
	if shutdown {
		return false
	}
	defer q.queue.Done(id)
	caughtUp, err := q.export(ctx, id)
	switch {
	case ctx.Err() != nil:
	case err != nil:
		slog.Warn("History export failed; retaining outbox for replay", "session_id", id, "error", err, "failures", q.queue.NumRequeues(id)+1)
		q.queue.AddRateLimited(id)
	case caughtUp:
		q.queue.Forget(id)
	default:
		q.queue.Forget(id)
		q.queue.Add(id)
	}
	return true
}

func Run(ctx context.Context, outbox Outbox, target, tokenFile, outboxChannel string, hub *wakeups.Hub, tls *peertls.ClientTLS, paging Paging) error {
	changed, unsubscribe, err := hub.Subscribe(outboxChannel)
	if err != nil {
		return err
	}
	defer unsubscribe()
	history, err := dialHistory(target, tokenFile, tls, paging.timeout())
	if err != nil {
		return err
	}
	defer history.Close()
	var rescan <-chan time.Time
	if paging.PendingScanInterval > 0 {
		ticker := time.NewTicker(paging.PendingScanInterval)
		defer ticker.Stop()
		rescan = ticker.C
	}
	queue := newExportQueue(workqueue.TypedRateLimitingQueueConfig[string]{}, func(ctx context.Context, sessionID string) (bool, error) {
		return exportSession(ctx, outbox, sessionID, target, history, paging)
	})
	tasks, taskCtx := errgroup.WithContext(ctx)
	for range exportConcurrency {
		tasks.Go(func() error {
			for queue.processNext(taskCtx) {
			}
			return nil
		})
	}
	tasks.Go(func() error {
		defer queue.queue.ShutDown()
		return queue.scanPending(taskCtx, outbox, target, changed, rescan)
	})
	return tasks.Wait()
}
