package historyexport

import (
	"context"
	"errors"
	"fmt"
	"io"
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

// ErrJournalReclaimed means a peer advanced the local floor past a live stream.
var ErrJournalReclaimed = errors.New("requested sampler journal prefix has been reclaimed")

// Snapshot is the Session description and event cursor read from the same durable sampler row.
// Keeping the cursor beside the description prevents an export from announcing newer metadata
// than the event prefix it is prepared to send.
type Snapshot struct {
	Description      *sampleradminpb.SessionDescription
	SourceID         string
	Cursor           uint64
	ReclaimedThrough uint64
	Pin              *JournalPin
	ProtectionOnly   bool
}

// JournalPin comes from the same local snapshot as the floor.
type JournalPin struct {
	Destination string
	StoreID     string
	Binding     *ingresspb.SamplerJournalBinding
}

// The initial data ACK cannot distinguish a restore from before protection.
// GetProtection uses the Sampler service identity and reports whether History
// still has both the announced snapshot and its committed entries.
func (s Snapshot) checkProtection(ctx context.Context, target, token string, tls *peertls.ClientTLS, timeout time.Duration) (bool, error) {
	if s.Pin == nil || s.Pin.Destination != target {
		return false, errors.New("reclaimed journal requires its original History destination")
	}
	conn, err := OpenJournalMaintenanceConn(target, token, tls, timeout)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	p, err := ingresspb.NewSamplerJournalRetentionClient(conn).GetProtection(ctx, s.Pin.Binding)
	if err != nil {
		return false, fmt.Errorf("verify reclaimed journal protection: %w", err)
	}
	if p.GetStoreId() != s.Pin.StoreID || p.GetWriterServiceUri() != peertls.CentralSamplerURI || !proto.Equal(p.GetBinding(), s.Pin.Binding) ||
		p.GetSealed() || p.GetProtectedThrough() < s.ReclaimedThrough || p.GetProtectedThrough() > p.GetLastCursor() {
		return false, fmt.Errorf("History conflicts with reclaimed journal: last=%d protected=%d floor=%d", p.GetLastCursor(), p.GetProtectedThrough(), s.ReclaimedThrough)
	}
	return p.GetLastCursor() == s.Cursor && p.GetSnapshotCursor() == s.Cursor, nil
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
	PendingSessions(context.Context, string, string, int, bool) ([]PendingSession, error)
}

// PendingSession is a committed outbox position. CoalesceTurn is empty for
// Sessions whose lifecycle or first export requires immediate admission.
type PendingSession struct {
	ID           string
	Entries      int
	CoalesceTurn string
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

// Paging controls journal reads, the scheduling quantum, and optional collection before queue admission.
type Paging struct {
	PageEntries         int
	PagesPerTurn        int
	Timeout             time.Duration
	PendingScanInterval time.Duration
	CoalesceWindow      time.Duration
	CoalesceEntries     int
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
	// Direct exports run immediately through the full quantum.
	paging.CoalesceWindow = 0
	_, err = exportSession(ctx, outbox, sessionID, target, history, tokenFile, tls, paging)
	return err
}

type exportTurn struct {
	caughtUp        bool
	allowCollection bool
}

// exportSession sends at most one scheduling quantum.
func exportSession(ctx context.Context, outbox Outbox, sessionID, target string, history *grpc.ClientConn, tokenFile string, tls *peertls.ClientTLS, paging Paging) (exportTurn, error) {
	pages := 0
	for refresh := 0; refresh < paging.PagesPerTurn; refresh++ {
		session, err := outbox.ExportSnapshot(ctx, sessionID)
		if err != nil {
			return exportTurn{}, err
		}
		if session.ReclaimedThrough > 0 {
			snapshotCovered, err := session.checkProtection(ctx, target, tokenFile, tls, paging.timeout())
			if err != nil {
				return exportTurn{}, err
			}
			// A restore can retain protection but lose the local suffix or its
			// metadata. Older History replies omit snapshot_cursor and replay.
			if session.ProtectionOnly && snapshotCovered {
				return exportTurn{caughtUp: true}, nil
			}
		}
		callCtx, cancel := context.WithTimeout(ctx, paging.timeout())
		completedSnapshot := false
		err = func() error {
			call, first, err := announceSampler(callCtx, history, session)
			if err != nil {
				return err
			}
			if first.GetCursor() < session.ReclaimedThrough {
				return fmt.Errorf("History cursor %d below reclaimed journal floor %d", first.GetCursor(), session.ReclaimedThrough)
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
				completedSnapshot = true
				return outbox.CommitCheckpoint(callCtx, sessionID, target, session.Cursor)
			}
			return nil
		}()
		cancel()
		if errors.Is(err, ErrJournalReclaimed) {
			// Reannounce within the same bounded scheduling quantum. Only a new
			// receiver ACK can authorize skipping the reclaimed entries.
			continue
		}
		if err != nil {
			return exportTurn{}, err
		}
		current, err := outbox.CurrentCursor(ctx, sessionID)
		if err != nil {
			return exportTurn{}, err
		}
		checkpoint, err := outbox.Checkpoint(ctx, sessionID, target)
		if err != nil {
			return exportTurn{}, err
		}
		caughtUp := checkpoint != nil && *checkpoint == current && session.Cursor == current
		// After completing the snapshot, let the scheduler classify later commits
		// against the advanced checkpoint. An unfinished snapshot stays ready.
		allowCollection := completedSnapshot && paging.CoalesceWindow > 0
		if caughtUp || pages == paging.PagesPerTurn || allowCollection {
			return exportTurn{caughtUp: caughtUp, allowCollection: allowCollection}, nil
		}
	}
	return exportTurn{}, nil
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
	queue := newExportQueue(workqueue.TypedRateLimitingQueueConfig[string]{}, func(ctx context.Context, sessionID string) (exportTurn, error) {
		return exportSession(ctx, outbox, sessionID, target, history, tokenFile, tls, paging)
	})
	defer queue.stopCollectionTimers()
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
		return queue.scanPending(taskCtx, outbox, target, changed, rescan, hub.Generation, paging)
	})
	return tasks.Wait()
}
