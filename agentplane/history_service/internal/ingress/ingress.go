// Package ingress serves SessionJournalIngress: a journal writer pushes each Session's journal here, one call per Session.
//
// Contract: agentplane/docs/runner_control.md § Event ingress. Every acknowledgement follows a commit, so the
// writer's resume point is always durable here; Store.Append accepts exact replays and serializes concurrent
// calls for one Session, so any replica serves any call.
package ingress

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	session_ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Service is the SessionJournalIngress server. Each call uses the subject admitted by the RPC method, and the
// Session it announces is bound to the ServiceAccount or Identity that first pushed it.
type Service struct {
	session_ingresspb.UnimplementedSessionJournalIngressServer
	History          *storage.Store
	Placement        dispatcherpb.JournalAuthorizationServiceClient
	CommitEntryLimit int
	CommitByteLimit  int
	FrameQueueLimit  int
	// SilenceLimit is how long a call may go without a frame before the ingress ends it. Journal writers
	// heartbeat on an idle call, so it exceeds the heartbeat interval the protocol names.
	SilenceLimit        time.Duration
	SamplerServiceActor string
}

type pushStream = grpc.BidiStreamingServer[session_ingresspb.PushRequest, session_ingresspb.PushResponse]

// pusher is a Push caller: an Environment Identity or an exact service actor.
type pusher interface{ isPusher() }

// identityPusher is a runner authenticated as an Identity, with the environment owning its workload
// credential.
type identityPusher struct {
	writer      storage.IdentityWriter
	environment storage.Environment
}

type serviceSamplerPusher struct{ actor storage.ServiceWriter }

type delegatingServiceSamplerPusher struct {
	actor     storage.ServiceWriter
	identity  storage.Identity
	sessionID string
}

func (identityPusher) isPusher()                 {}
func (serviceSamplerPusher) isPusher()           {}
func (delegatingServiceSamplerPusher) isPusher() {}

func (s *Service) Push(stream pushStream) error {
	ctx := stream.Context()
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	var caller pusher
	switch admission := admission.(type) {
	case auth.IdentityAdmission:
		if caller, err = newIdentityPusher(admission.Caller); err != nil {
			return err
		}
	case auth.ServiceAdmission:
		caller = serviceSamplerPusher{actor: storage.ServiceWriter{SPIFFEID: admission.Caller.SPIFFEID}}
	case auth.DelegatedServiceIdentityAdmission:
		session := admission.Provenance.GetSession()
		if session == nil {
			return status.Error(codes.PermissionDenied, "a delegating sampler names the Session it pushes")
		}
		caller = delegatingServiceSamplerPusher{
			actor:     storage.ServiceWriter{SPIFFEID: admission.Actor.SPIFFEID},
			identity:  storage.Identity{Name: admission.EffectiveCaller.Name, UID: admission.EffectiveCaller.UID},
			sessionID: session.GetSessionId(),
		}
	default:
		return status.Error(codes.PermissionDenied, "caller cannot write a Session journal")
	}
	frames := readFrames(stream, s.FrameQueueLimit)
	defer frames.stop()
	c := &pushCall{history: s.History, silenceLimit: s.SilenceLimit, stream: stream, frames: frames, log: slog.Default(), service: s}
	return c.failure(c.run(ctx, caller))
}

func samplerServiceWriter(caller pusher) (storage.ServiceWriter, bool) {
	switch caller := caller.(type) {
	case serviceSamplerPusher:
		return caller.actor, true
	case delegatingServiceSamplerPusher:
		return caller.actor, true
	default:
		return storage.ServiceWriter{}, false
	}
}

// newIdentityPusher requires the exact Environment proven by the live registration.
func newIdentityPusher(caller auth.IdentityPrincipal) (identityPusher, error) {
	owner := caller.Workload.Environment
	if owner.UID == "" {
		return identityPusher{}, status.Error(codes.PermissionDenied, "the workload credential is not an Environment's")
	}
	// The controller registers the runner under the Environment's name.
	// Keep this label from the verified certificate for History display and
	// search. Only the Environment UID from Policy can establish the writer.
	if owner.Name == "" {
		if registration, err := workloadid.Parse(caller.Workload.CredentialURI); err == nil {
			owner.Name = registration.Name
		}
	}
	return identityPusher{
		writer:      storage.IdentityWriter{Identity: storage.Identity{Name: caller.Identity.Name, UID: caller.Identity.UID}},
		environment: storage.Environment{Name: owner.Name, UID: owner.UID},
	}, nil
}

type pushCall struct {
	exporter     *dispatcherpb.CheckJournalExporterRequest
	history      *storage.Store
	silenceLimit time.Duration
	stream       pushStream
	frames       *frameReader
	log          *slog.Logger
	service      *Service
	// revalidate overrides stream admission checks in focused journal tests. Production calls leave
	// it nil and revalidate the admitted workload on every durable write.
	revalidate func(context.Context) error
}

func (c *pushCall) revalidateStream(ctx context.Context) error {
	check := c.revalidate
	if check == nil {
		check = auth.RevalidateStream
	}
	if err := check(ctx); err != nil {
		return err
	}
	if c.exporter != nil {
		_, err := c.service.Placement.CheckJournalExporter(ctx, c.exporter)
		return err
	}
	return nil
}

func (c *pushCall) run(ctx context.Context, caller pusher) error {
	first, timedOut, err := c.frames.next(c.silenceLimit)
	switch {
	case errors.Is(err, io.EOF):
		return status.Error(codes.InvalidArgument, "the call ended unannounced")
	case err != nil:
		return err
	case timedOut:
		return status.Error(codes.Unavailable, "no announcement")
	}
	announce := first.GetAnnounce()
	sampler := first.GetSamplerAnnounce()
	var environmentUID string
	var executionIdentity *storage.Identity
	if sampler != nil {
		serviceActor, ok := samplerServiceWriter(caller)
		if !ok || c.service.SamplerServiceActor == "" || serviceActor.SPIFFEID != c.service.SamplerServiceActor {
			return status.Error(codes.PermissionDenied, "central sampler service is not authorized")
		}
		announce = sampler.GetSession()
		executor := sampler.GetExecutor()
		if announce == nil || announce.GetSpec().GetPlacement().GetCentralSamplerV1() == nil ||
			!sessionplacement.ValidExecutorLegacy(executor) ||
			sessionplacement.TargetUID(announce.GetSpec().GetPlacement()) != executor.GetTarget().GetUid() {
			return status.Error(codes.InvalidArgument, "central sampler announcement is incomplete")
		}
		if _, err := uuid.Parse(executor.GetTarget().GetUid()); err != nil {
			return status.Error(codes.InvalidArgument, "executor UID is not a UUID")
		}
		environmentUID = executor.GetTarget().GetUid()
	} else {
		if announce == nil {
			return status.Error(codes.InvalidArgument, "the first frame is not an announcement")
		}
		if announce.GetSpec().GetPlacement().GetCentralSamplerV1() != nil {
			return status.Error(codes.PermissionDenied, "central Sessions require a sampler announcement")
		}
		switch caller := caller.(type) {
		case delegatingServiceSamplerPusher, serviceSamplerPusher:
			return status.Error(codes.PermissionDenied, "a delegating sampler announces a central Session")
		case identityPusher:
			environmentUID = caller.environment.UID
			// Older streams can omit placement. Check every supplied host before
			// binding a writer, including streams without a HarnessStore.
			if host := announce.GetSpec().GetPlacement().GetEnvironmentHosted(); host != nil &&
				!sessionplacement.MatchesHost(host, environmentUID, caller.environment.Name) {
				return status.Error(codes.InvalidArgument, "native placement does not match the authenticated host")
			}
		}
	}
	// The Dispatcher records the Identity a Session executes as; only a writer that can vouch for it
	// is retained: an Identity runner running as it, a central sampler acting for it, or a
	// configured central sampler relaying it.
	if identity := announce.GetExecutionIdentity(); identity != nil {
		if identity.GetUid() == "" {
			return status.Error(codes.InvalidArgument, "execution identity is incomplete")
		}
		announced := storage.Identity{Name: identity.GetName(), UID: identity.GetUid()}
		switch caller := caller.(type) {
		case identityPusher:
			if announced.UID != caller.writer.UID {
				return status.Error(codes.PermissionDenied, "session execution identity does not match the runner identity")
			}
			executionIdentity = &announced
		case delegatingServiceSamplerPusher:
			if announced.UID != caller.identity.UID {
				return status.Error(codes.PermissionDenied, "session execution identity does not match the delegated Identity")
			}
			executionIdentity = &announced
		case serviceSamplerPusher:
			return status.Error(codes.PermissionDenied, "a service sampler must delegate the Session execution Identity")
		}
	} else if _, delegating := caller.(delegatingServiceSamplerPusher); delegating {
		return status.Error(codes.PermissionDenied, "the delegated Identity is not the session execution identity")
	}
	// The feed snapshot is stored under the canonical spelling, so only that one is accepted.
	sessionID, err := canonicaluuid.ParseCanonical(announce.GetSessionId())
	if errors.Is(err, canonicaluuid.ErrNonCanonical) {
		return status.Error(codes.InvalidArgument, "the Session ID is not a canonical UUID")
	}
	if err != nil {
		return status.Error(codes.InvalidArgument, "the Session ID is not a UUID")
	}
	if delegating, ok := caller.(delegatingServiceSamplerPusher); ok && delegating.sessionID != announce.GetSessionId() {
		return status.Error(codes.PermissionDenied, "the announced Session is not the one the delegation names")
	}
	c.log = c.log.With("session_id", sessionID)
	if announce.GetExporterGeneration() != 0 || announce.GetHarnessStoreUid() != "" {
		placement := announce.GetSpec().GetPlacement()
		if sampler != nil || executionIdentity == nil || announce.GetExporterGeneration() < 1 || announce.GetHarnessStoreUid() == "" || placement.GetEnvironmentHosted() == nil || environmentUID == "" {
			return status.Error(codes.InvalidArgument, "incomplete native exporter")
		}
		if c.service == nil || c.service.Placement == nil {
			return status.Error(codes.Unavailable, "native placement authorization unavailable")
		}
		c.exporter = &dispatcherpb.CheckJournalExporterRequest{SessionId: announce.SessionId, ExecutionIdentity: &identitypb.Identity{Uid: announce.GetExecutionIdentity().GetUid()}, EnvironmentUid: environmentUID, HarnessStoreUid: announce.HarnessStoreUid, PlacementGeneration: announce.ExporterGeneration}
	}
	var checkpoint storage.Checkpoint
	if err := c.revalidateStream(ctx); err != nil {
		return err
	}
	switch caller := caller.(type) {
	case identityPusher:
		c.history = c.history.ForPlacedStream(sessionID, caller.writer, caller.environment, announce.GetExporterGeneration())
		checkpoint, err = c.history.BindIdentityWriter(ctx, sessionID, caller.writer, caller.environment, executionIdentity)
	case serviceSamplerPusher:
		executor := sampler.GetExecutor()
		checkpoint, err = c.history.BindServiceWriter(ctx, sessionID, caller.actor, storage.Environment{
			Name: executor.GetTarget().GetName(), UID: environmentUID,
		}, executionIdentity)
	case delegatingServiceSamplerPusher:
		executor := sampler.GetExecutor()
		checkpoint, err = c.history.BindServiceWriter(ctx, sessionID, caller.actor, storage.Environment{
			Name: executor.GetTarget().GetName(), UID: environmentUID,
		}, executionIdentity)
	}
	if err != nil {
		return err
	}
	if c.exporter != nil && checkpoint.Cursor > announce.LastCursor {
		return status.Error(codes.FailedPrecondition, "journal behind committed history")
	}
	if checkpoint.Seal != nil && announce.IncarnationUid != nil {
		// An incarnation other than the one that sealed continues the journal; the same one gets the seal back.
		if err := c.revalidateStream(ctx); err != nil {
			return err
		}
		if checkpoint, err = c.history.ReopenSealed(ctx, sessionID, announce.GetIncarnationUid(), announce.GetLastCursor()); err != nil {
			return err
		}
	}
	isSampler := sampler != nil
	initial := &session_ingresspb.PushResponse{
		Cursor: checkpoint.Cursor, Sealed: checkpoint.Seal != nil,
	}
	if isSampler {
		initial.BatchLimits = c.service.batchLimits()
	}
	if err := c.stream.Send(initial); err != nil {
		return err
	}
	if checkpoint.Seal != nil {
		return nil
	}
	j := &journal{
		history: c.history, sessionID: sessionID, announce: announce, committed: checkpoint.Cursor,
		last: checkpoint.Cursor, revalidate: c.revalidateStream, sampler: isSampler,
	}
	if err := j.commit(ctx, storage.AppendTriggerUnknown); err != nil {
		return err
	}
	return c.receive(ctx, j)
}

// Reserve a field tag and up to four length bytes for each nested entry
// and the enclosing batch inside the default 4 MiB gRPC receive limit.
func (s *Service) batchLimits() *session_ingresspb.BatchLimits {
	maxPayload := (4 << 20) - 5*(s.CommitEntryLimit+1)
	return &session_ingresspb.BatchLimits{
		MaxEntries:    uint32(s.CommitEntryLimit),
		MaxEntryBytes: uint32(min(s.CommitByteLimit, maxPayload)),
	}
}

func (c *pushCall) receive(ctx context.Context, j *journal) error {
	for {
		frame, timedOut, err := c.frames.next(c.silenceLimit)
		switch {
		case errors.Is(err, io.EOF):
			// The writer reconnects and resumes after the last acknowledgement; keep what arrived.
			return j.commit(ctx, storage.AppendTriggerEOF)
		case err != nil:
			return err
		case timedOut:
			return status.Error(codes.Unavailable, "no frame within the silence limit")
		}
		switch body := frame.GetFrame().(type) {
		case *session_ingresspb.PushRequest_Heartbeat:
			// An idle writer counts the call alive only while acknowledgements arrive, so every heartbeat gets one.
			if len(j.batch) > 0 {
				if err := c.commitAndAcknowledge(ctx, j, storage.AppendTriggerHeartbeat); err != nil {
					return err
				}
			} else if err := c.revalidateStream(ctx); err != nil {
				return err
			} else if err := c.acknowledge(j.committed, false); err != nil {
				return err
			}
		case *session_ingresspb.PushRequest_Batch:
			limits := c.service.batchLimits()
			entries := body.Batch.GetEntries()
			if !j.sampler || len(j.batch) != 0 || len(entries) == 0 || len(entries) > int(limits.MaxEntries) {
				return status.Error(codes.InvalidArgument, "expected a bounded Sampler batch at a commit boundary")
			}
			for _, entry := range entries {
				size := proto.Size(entry)
				if j.batchBytes+size > int(limits.MaxEntryBytes) {
					return status.Error(codes.InvalidArgument, "Sampler batch exceeds the byte limit")
				}
				if err := j.take(entry, size); err != nil {
					return err
				}
			}
			if err := c.commitAndAcknowledge(ctx, j, storage.AppendTriggerSamplerBatch); err != nil {
				return err
			}
		case *session_ingresspb.PushRequest_Entry:
			size := proto.Size(body.Entry)
			if len(j.batch) > 0 && j.batchBytes+size > c.service.CommitByteLimit {
				if err := j.commit(ctx, storage.AppendTriggerByteLimit); err != nil {
					return err
				}
			}
			if err := j.take(body.Entry, size); err != nil {
				return err
			}
			// Sampler sends a heartbeat after each oversized entry.
			// An empty receive queue mid-page is just a scheduling gap. Runners
			// can wait for an ACK before sending more, so drain them immediately.
			switch {
			case len(j.batch) >= c.service.CommitEntryLimit:
				if err := c.commitAndAcknowledge(ctx, j, storage.AppendTriggerEntryLimit); err != nil {
					return err
				}
			case j.batchBytes >= c.service.CommitByteLimit:
				if err := c.commitAndAcknowledge(ctx, j, storage.AppendTriggerByteLimit); err != nil {
					return err
				}
			case !j.sampler && !c.frames.ready():
				if err := c.commitAndAcknowledge(ctx, j, storage.AppendTriggerRunnerDrain); err != nil {
					return err
				}
			}
		case *session_ingresspb.PushRequest_Sealed:
			if err := j.seal(ctx, body.Sealed); err != nil {
				return err
			}
			return c.acknowledge(j.committed, true)
		default:
			return status.Error(codes.InvalidArgument, "unexpected frame")
		}
	}
}

func (c *pushCall) commitAndAcknowledge(ctx context.Context, j *journal, trigger storage.AppendTrigger) error {
	if err := j.commit(ctx, trigger); err != nil {
		return err
	}
	return c.acknowledge(j.committed, false)
}

func (c *pushCall) acknowledge(cursor uint64, sealed bool) error {
	return c.stream.Send(&session_ingresspb.PushResponse{Cursor: cursor, Sealed: sealed})
}

// failure answers a failed call. Refusals are already status errors; the message of any other error can carry
// SQL or connection details, so the client gets a fixed one and the log the cause.
func (c *pushCall) failure(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, storage.ErrWriterMismatch):
		c.log.Warn("push refused: the Session belongs to another writer", "error", err)
		return status.Error(codes.PermissionDenied, "the Session belongs to another writer")
	case errors.Is(err, storage.ErrEnvironmentMismatch):
		c.log.Warn("push refused: the Session belongs to another environment", "error", err)
		return status.Error(codes.PermissionDenied, "the Session belongs to another environment")
	case errors.Is(err, storage.ErrExecutionIdentityMismatch):
		c.log.Warn("push refused: the Session execution principal differs from retained identity", "error", err)
		return status.Error(codes.PermissionDenied, "the Session execution principal differs from retained identity")
	case errors.Is(err, storage.ErrConflict):
		c.log.Warn("push refused", "error", err)
		return status.Error(codes.FailedPrecondition, "the journal differs from committed history")
	case status.Code(err) != codes.Unknown:
		return err
	default:
		c.log.Warn("push failed", "error", err)
		return status.Error(codes.Unavailable, "history or authentication unavailable")
	}
}

// journal is one call's view of a Session: what it committed and what the writer may send next.
type journal struct {
	history    *storage.Store
	sessionID  uuid.UUID
	announce   *sessionpb.Attached
	sampler    bool
	revalidate func(context.Context) error
	committed  uint64
	// last is the cursor of the last entry this call carried, or the committed cursor before it carried any.
	last uint64
	// started is set by the call's first entry, which may start anywhere through one past the committed
	// cursor; every later one follows the last.
	started          bool
	batch            []*eventlogpb.EventEntry
	batchBytes       int
	snapshotRecorded bool
}

func (j *journal) take(entry *eventlogpb.EventEntry, size int) error {
	switch {
	case entry.GetOrigin().GetPlacementGeneration() < 0 || entry.GetOrigin().GetPlacementGeneration() > j.announce.GetExporterGeneration():
		return status.Error(codes.InvalidArgument, "invalid producing generation")
	case !j.started && (entry.GetCursor() < 1 || entry.GetCursor() > j.committed+1):
		return status.Error(codes.InvalidArgument, "the first entry leaves a gap")
	case j.started && entry.GetCursor() != j.last+1:
		return status.Error(codes.InvalidArgument, "entries are not consecutive")
	}
	j.started, j.last = true, entry.GetCursor()
	j.batch = append(j.batch, entry)
	j.batchBytes += size
	return nil
}

func (j *journal) commit(ctx context.Context, trigger storage.AppendTrigger) error {
	if len(j.batch) > 0 {
		if err := j.revalidate(ctx); err != nil {
			return err
		}
		committed, err := j.history.AppendWithTrigger(ctx, j.sessionID, j.batch, trigger)
		if err != nil {
			return err
		}
		j.committed, j.batch, j.batchBytes = committed, j.batch[:0], 0
	}
	// The announced snapshot is stored once history covers it.
	if !j.snapshotRecorded && j.committed >= j.announce.GetLastCursor() {
		if err := j.revalidate(ctx); err != nil {
			return err
		}
		if err := j.history.RecordFeedState(ctx, j.sessionID, &historypb.SessionFeedState{Attached: j.announce}); err != nil {
			return err
		}
		j.snapshotRecorded = true
	}
	return nil
}

func (j *journal) seal(ctx context.Context, sealed *sessionpb.Sealed) error {
	if sealed.GetCursor() != j.last {
		return status.Error(codes.InvalidArgument, "the seal does not follow the last entry")
	}
	if err := j.commit(ctx, storage.AppendTriggerSeal); err != nil {
		return err
	}
	if err := j.revalidate(ctx); err != nil {
		return err
	}
	return j.history.RecordFeedState(ctx, j.sessionID, &historypb.SessionFeedState{Attached: j.announce, Sealed: sealed})
}

type received struct {
	frame *session_ingresspb.PushRequest
	err   error
}

// frameReader reads the call's frames on a goroutine, so waiting for one with a timeout never abandons a read.
type frameReader struct {
	queue chan received
	done  chan struct{}
}

func readFrames(stream pushStream, frameQueueLimit int) *frameReader {
	f := &frameReader{queue: make(chan received, frameQueueLimit), done: make(chan struct{})}
	go func() {
		for {
			frame, err := stream.Recv()
			select {
			case f.queue <- received{frame: frame, err: err}:
			case <-f.done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return f
}

func (f *frameReader) stop() { close(f.done) }

func (f *frameReader) ready() bool { return len(f.queue) > 0 }

// next returns the next frame; io.EOF once the writer has closed its side of the call; or timedOut after
// timeout without either.
func (f *frameReader) next(timeout time.Duration) (frame *session_ingresspb.PushRequest, timedOut bool, err error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case item := <-f.queue:
		return item.frame, false, item.err
	case <-timer.C:
		return nil, true, nil
	}
}
