package coordinator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"

	runtimecontrol "github.com/agentydragon/ducktape/agentplane/env/runtime/control"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/cosistate"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/lifecycle"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/retained"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/workspace"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/journal"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/observability"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/session_instructions"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func (r *Runtime) createSession(ctx context.Context, request *harnesshostpb.CreateSessionRequest) (attached *sessionpb.Attached, resultErr error) {
	ctx, span := observability.Start(
		ctx, "Environment Runtime CreateSession",
		trace.WithAttributes(
			attribute.String("session.id", request.GetSessionId()),
			attribute.String("sandbox.name", r.config.Launch.GetSandbox().GetName()),
		),
	)
	defer func() { observability.End(span, resultErr) }()
	if request.Spec == nil {
		return nil, status.Error(codes.InvalidArgument, "spec is required")
	}
	if _, err := retained.ValidateSessionID(request.SessionId); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err := validateExecutionIdentity(request.GetExecutionIdentity()); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	expected, err := r.authorizeSession(ctx, true)
	if err != nil {
		return nil, err
	}
	if r.isClosing() {
		return nil, status.Error(codes.Aborted, "this Sandbox is quiesced")
	}
	spec := proto.CloneOf(request.Spec)
	spec.Instructions = sessioninstructions.Compose(r.config.PlatformInstructions, request.SessionId, spec.Instructions)
	placement := spec.GetPlacement().GetEnvironmentHosted()
	sandbox := r.config.Launch.GetSandbox()
	if placement == nil || (placement.GetHarness() != sessionpb.Harness_HARNESS_CLAUDE && placement.GetHarness() != sessionpb.Harness_HARNESS_CODEX) ||
		!matchesSandbox(placement.GetEnvironment(), placement.GetEnvironmentUid(), sandbox.GetName(), sandbox.GetUid()) {
		return nil, status.Error(codes.InvalidArgument, "spec.environment_hosted must select this exact environment and a native harness")
	}
	if !filepath.IsAbs(spec.Cwd) || spec.Model == "" {
		return nil, status.Error(codes.InvalidArgument, "spec.cwd must be absolute and spec.model is required")
	}
	if _, err := workspace.Resolve(spec.Cwd, r.config.WorkspaceRoot); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if len(request.GetSetupScript()) > 65536 {
		return nil, status.Error(codes.InvalidArgument, "setup_script exceeds 65536 UTF-8 bytes")
	}
	// Serialize reservation identity, but never hold the quiesce barrier across the
	// HTTP model lookup: quiesce can reject a late creation before its durable write.
	r.createMu.Lock()
	defer r.createMu.Unlock()
	exists, err := r.store.Exists(request.SessionId)
	if err != nil {
		return nil, rpcError(err)
	}
	if exists {
		if err := r.withSessionAdmission(ctx, true, &expected, func() error {
			if err := r.changeAdmissionsLocked(1); err != nil {
				return err
			}
			r.idleSince = nil
			return nil
		}); err != nil {
			return nil, rpcError(err)
		}
		defer r.finishAdmission(&resultErr)
		record, err := r.store.Read(request.SessionId)
		if err != nil {
			return nil, rpcError(err)
		}
		if err := checkDelivery(request.GetGuard(), record); err != nil {
			return nil, err
		}
		if request.SetupScript != nil && !retained.MatchesSetupScript(record, request.GetSetupScript()) {
			return nil, status.Error(codes.AlreadyExists, "session exists with a different setup script")
		}
		if !compatibleExecutionIdentity(record.ExecutionIdentity, request.GetExecutionIdentity()) {
			return nil, status.Error(codes.AlreadyExists, "session exists with a different execution identity")
		}
		if err := r.sessions.RetryFresh(r.lifecycleContext, request.SessionId); err != nil {
			return nil, rpcError(err)
		}
		s, err := r.sessions.Wait(r.lifecycleContext, request.SessionId)
		if err != nil {
			return nil, rpcError(err)
		}
		attached := s.Attached()
		if !sameReservation(attached.Spec, spec, sandbox.GetName(), sandbox.GetUid()) {
			return nil, status.Errorf(codes.AlreadyExists, "session %s exists with a different spec", request.GetSessionId())
		}
		return attached, nil
	}
	if guard := request.GetGuard(); guard.GetPlacementGeneration() != 1 || guard.GetEnvironmentUid() != r.config.Launch.GetSandbox().GetUid() {
		return nil, status.Error(codes.FailedPrecondition, "only initial placement can reserve a new Session")
	}
	if request.GetGuard().GetContinuation() != nil {
		return nil, status.Error(codes.FailedPrecondition, "original Session record unavailable")
	}
	if request.GetExecutionIdentity() == nil {
		return nil, status.Error(codes.InvalidArgument, "execution_identity is required for a new Session")
	}
	budget, err := r.config.ResolveModelConfig(ctx, placement.GetHarness(), spec.Model)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	record, err := retained.NewRecord(spec, request.GetSetupScript(), budget)
	if err != nil {
		return nil, rpcError(err)
	}
	record.ExecutionIdentity = proto.CloneOf(request.GetExecutionIdentity())
	record.PlacementGeneration = 1
	record.PlacementExport = r.config.Launch.GetScopeRuntimeState() && r.config.HarnessStoreUID != ""
	admitted := false
	s, err := r.sessions.ReserveFresh(r.lifecycleContext, request.SessionId, func() error {
		return r.withSessionAdmission(ctx, true, &expected, func() error {
			if err := r.changeAdmissionsLocked(1); err != nil {
				return err
			}
			r.idleSince = nil
			admitted = true
			if err := r.store.Write(request.SessionId, record); err != nil {
				// COSI can persist the record before reporting failure, leaving its
				// in-memory view stale. Revoke admission while holding the same lock
				// as the write; only a restart can reload the durable outcome.
				r.failLocked(fmt.Errorf("reserve Session %s: %w", request.SessionId, err))
				return err
			}
			return nil
		})
	})
	if admitted {
		defer r.finishAdmission(&resultErr)
	}
	if err != nil {
		return nil, rpcError(err)
	}
	r.changed()
	return s.Attached(), nil
}

func matchesSandbox(legacy *sessionpb.ExactEnvironment, uid, name, expectedUID string) bool {
	return expectedUID != "" && sessionplacement.DestinationUID(legacy, uid) == expectedUID &&
		(legacy == nil || (name != "" && legacy.GetName() == name))
}

// Check both legacy names against the launch before comparing private copies.
// The caller already validated incoming and owns the copy passed here.
func sameReservation(stored, incoming *sessionpb.SessionSpec, name, uid string) bool {
	host := stored.GetPlacement().GetEnvironmentHosted()
	if !matchesSandbox(host.GetEnvironment(), host.GetEnvironmentUid(), name, uid) {
		return false
	}
	if proto.Equal(stored, incoming) {
		return true
	}
	prior := proto.CloneOf(stored)
	return sessionplacement.NormalizeForComparison(prior.GetPlacement()) &&
		sessionplacement.NormalizeForComparison(incoming.GetPlacement()) && proto.Equal(prior, incoming)
}

func (r *Runtime) fenceSession(ctx context.Context, request *harnesshostpb.FenceSessionRequest) (resultErr error) {
	if _, err := r.authorizeSession(ctx, false); err != nil {
		return err
	}
	if request.GetGuard() == nil || request.GetSessionId() == "" {
		return status.Error(codes.InvalidArgument, "placement guard and Session ID required")
	}
	r.createMu.Lock()
	defer r.createMu.Unlock()
	r.deliveryMu.Lock()
	defer r.deliveryMu.Unlock()
	if err := r.withSessionAdmission(ctx, false, nil, func() error {
		return r.changeAdmissionsLocked(1)
	}); err != nil {
		return rpcError(err)
	}
	defer r.finishAdmission(&resultErr)
	record, err := r.store.Read(request.SessionId)
	if err != nil {
		return rpcError(err)
	}
	if err := matchPlacement(request.Guard, record); err != nil {
		return err
	}
	if record.AdmissionFenced {
		return nil
	}
	if err := r.store.FenceAdmission(request.SessionId); err != nil {
		// The durable write may have succeeded even if the process-local
		// view did not advance. Fail closed until a restart reloads it.
		r.fail(err)
		return rpcError(err)
	}
	return nil
}

// InspectHandoff reads the retired Environment's scoped Session records on the
// destination's state volume. The source database lock excludes a still-running
// Runtime; the durable seals exclude an unclean exit.
func (h *harnessHost) InspectHandoff(ctx context.Context, req *harnesshostpb.InspectHandoffRequest) (*harnesshostpb.InspectHandoffResponse, error) {
	r := h.runtime
	r.createMu.Lock()
	defer r.createMu.Unlock()
	_, seal, _, err := r.inspectHandoff(ctx, req)
	if err != nil {
		return nil, err
	}
	return &harnesshostpb.InspectHandoffResponse{Seal: seal, LocalClosure: seal == nil}, nil
}

func (h *harnessHost) RestoreHandoff(ctx context.Context, req *harnesshostpb.RestoreHandoffRequest) (_ *harnesshostpb.RestoreHandoffResponse, resultErr error) {
	r := h.runtime
	handoff := req.GetHandoff()
	expected, err := r.authorizeSession(ctx, true)
	if err != nil {
		return nil, err
	}
	id := handoff.GetSessionId()
	if _, err := retained.ValidateSessionID(id); err != nil || req.GetLocalClosure() != (req.GetSeal() == nil) || (!req.GetLocalClosure() && req.GetSeal().GetIncarnationUid() == "") {
		return nil, status.Error(codes.InvalidArgument, "Session ID and seal required")
	}
	r.createMu.Lock()
	defer r.createMu.Unlock()
	exists, err := r.store.Exists(id)
	if err != nil {
		return nil, rpcError(err)
	}
	if exists {
		record, err := r.store.Read(id)
		if err != nil {
			return nil, rpcError(err)
		}
		sandbox := r.config.Launch.GetSandbox()
		if record.AdmissionFenced || !sameHandoff(handoff, record.GetHandoff(), sandbox.GetName(), sandbox.GetUid()) ||
			!proto.Equal(req.Seal, record.GetHandoffSeal()) {
			return nil, status.Error(codes.AlreadyExists, "Session already has a different reservation")
		}
		if _, err := r.sessions.Wait(ctx, id); err != nil {
			return nil, rpcError(err)
		}
		return &harnesshostpb.RestoreHandoffResponse{PlacementGeneration: record.PlacementGeneration}, nil
	}
	next, seal, ack, err := r.inspectHandoff(ctx, handoff)
	if err != nil {
		return nil, err
	}
	if !proto.Equal(seal, req.Seal) {
		return nil, status.Error(codes.FailedPrecondition, "handoff seal changed")
	}
	if _, err := workspace.Resolve(next.Cwd, r.config.WorkspaceRoot); err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "destination workspace unavailable: %v", err)
	}
	next.Handoff = proto.CloneOf(handoff)
	next.HandoffSeal = seal
	admitted := false
	err = r.withSessionAdmission(ctx, true, &expected, func() error {
		if err := r.changeAdmissionsLocked(1); err != nil {
			return err
		}
		admitted = true
		// Preserve the actual committed prefix, even when the local seal is ahead.
		if ack != nil {
			if err := r.store.WriteAcknowledgement(id, *ack); err != nil {
				r.failLocked(fmt.Errorf("restore acknowledgement: %w", err))
				return err
			}
		}
		if err := r.store.Write(id, next); err != nil {
			r.failLocked(fmt.Errorf("restore Session: %w", err))
			return err
		}
		return nil
	})
	if admitted {
		defer r.finishAdmission(&resultErr)
	}
	if err != nil {
		return nil, rpcError(err)
	}
	// Let the retained-record controller reopen the journal and recover
	// interrupted work; a fresh reservation would skip recovery.
	if _, err := r.sessions.Wait(ctx, id); err != nil {
		return nil, rpcError(err)
	}
	r.changed()
	return &harnesshostpb.RestoreHandoffResponse{PlacementGeneration: next.PlacementGeneration}, nil
}

// A lost restore reply can be retried using either destination encoding.
func sameHandoff(request, receipt *harnesshostpb.InspectHandoffRequest, name, uid string) bool {
	normalize := func(handoff *harnesshostpb.InspectHandoffRequest) *harnesshostpb.InspectHandoffRequest {
		if !matchesSandbox(handoff.GetDestination(), handoff.GetDestinationEnvironmentUid(), name, uid) {
			return nil
		}
		if handoff.GetDestination() != nil {
			return handoff
		}
		copy := proto.CloneOf(handoff)
		copy.Destination, copy.DestinationEnvironmentUid = &sessionpb.ExactEnvironment{Name: name, Uid: uid}, ""
		return copy
	}
	previous := normalize(receipt)
	return previous != nil && proto.Equal(previous, normalize(request))
}

func (r *Runtime) inspectHandoff(ctx context.Context, req *harnesshostpb.InspectHandoffRequest) (*retained.Record, *sessionpb.Sealed, *retained.Acknowledgement, error) {
	if _, err := r.authorizeSession(ctx, true); err != nil {
		return nil, nil, nil, err
	}
	if _, err := retained.ValidateSessionID(req.GetSessionId()); err != nil {
		return nil, nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	launch := r.config.Launch
	if !launch.GetScopeRuntimeState() || r.config.HarnessStoreUID == "" || r.config.HarnessStoreUID != req.GetPrevious().GetContinuation().GetHarnessStoreUid() ||
		!matchesSandbox(req.GetDestination(), req.GetDestinationEnvironmentUid(), launch.GetSandbox().GetName(), launch.GetSandbox().GetUid()) {
		return nil, nil, nil, status.Error(codes.FailedPrecondition, "destination or HarnessStore changed")
	}
	uid, err := uuid.Parse(req.GetPrevious().GetEnvironmentUid())
	if err != nil || uid == uuid.Nil || uid.String() != req.GetPrevious().GetEnvironmentUid() || uid.String() == launch.GetSandbox().GetUid() {
		return nil, nil, nil, status.Error(codes.InvalidArgument, "expected an exact previous Environment UID")
	}
	previous := sessionStore(filepath.Join(r.config.StateDir, "environments", uid.String()))
	if _, err := os.Stat(previous.Path); err != nil {
		return nil, nil, nil, status.Errorf(codes.FailedPrecondition, "previous Runtime state unavailable: %v", err)
	}
	source, backing, err := cosistate.Open(lifecycle.Namespace, previous)
	if err != nil {
		return nil, nil, nil, status.Errorf(codes.FailedPrecondition, "previous Runtime state unavailable or still in use: %v", err)
	}
	defer backing.Close()
	envSeal, found, err := cosistate.ReadEnvironmentSeal(ctx, source)
	if err != nil || !found {
		return nil, nil, nil, status.Error(codes.FailedPrecondition, "missing previous Environment seal")
	}
	store, err := retained.OpenStore(filepath.Join(r.config.StateDir, "sessions"), source, r.config.HarnessStoreUID)
	if err != nil {
		return nil, nil, nil, rpcError(err)
	}
	record, err := store.Read(req.SessionId)
	if err != nil {
		return nil, nil, nil, rpcError(err)
	}
	ack, err := store.ReadAcknowledgement(req.SessionId)
	if err != nil {
		return nil, nil, nil, rpcError(err)
	}
	next, seal, err := prepareSuccessor(record, envSeal, ack, req)
	if err != nil {
		return nil, nil, nil, err
	}
	path := filepath.Join(r.config.StateDir, "sessions", req.SessionId, "journal.sqlite")
	if _, err := os.Stat(path); err != nil {
		return nil, nil, nil, status.Errorf(codes.FailedPrecondition, "retained journal unavailable: %v", err)
	}
	log, err := journal.Open(ctx, path, record.EventSourceId)
	if err != nil {
		return nil, nil, nil, rpcError(err)
	}
	defer log.Close()
	end := log.SealState()
	if end == nil || end.IncarnationUID != envSeal.IncarnationUID || log.LastCursor() != end.Cursor || !validExportProgress(end.Cursor, seal, ack) {
		return nil, nil, nil, status.Error(codes.FailedPrecondition, "retained journal seal mismatch")
	}
	return next, seal, ack, nil
}

func validExportProgress(end uint64, legacy *sessionpb.Sealed, ack *retained.Acknowledgement) bool {
	if legacy != nil {
		return legacy.Cursor == end
	}
	return ack == nil || (ack.Cursor <= end && (!ack.Sealed || ack.Cursor == end))
}

// prepareSuccessor verifies the source records while the destination holds
// exclusive access to the retained store. Never synthesize a new conversation
// or event source when the former host did not seal cleanly.
func prepareSuccessor(record *retained.Record, envSeal cosistate.EnvironmentSeal, ack *retained.Acknowledgement, req *harnesshostpb.InspectHandoffRequest) (*retained.Record, *sessionpb.Sealed, error) {
	owner, previous := req.GetExecutionIdentity(), req.GetPrevious()
	destinationUID := sessionplacement.DestinationUID(req.GetDestination(), req.GetDestinationEnvironmentUid())
	if record == nil || envSeal.IncarnationUID == "" || (!record.PlacementExport && (ack == nil || !ack.Sealed)) {
		return nil, nil, status.Error(codes.FailedPrecondition, "previous Environment did not seal this Session")
	}
	if owner.GetName() == "" || owner.GetUid() == "" || !proto.Equal(owner, record.ExecutionIdentity) {
		return nil, nil, status.Error(codes.FailedPrecondition, "Session execution Identity changed")
	}
	if previous.GetContinuation().GetNativeSessionId() == "" || previous.GetEnvironmentUid() == "" ||
		record.EventSourceId == "" || (req.GetDestination() != nil && req.GetDestination().GetName() == "") || destinationUID == "" || destinationUID == previous.GetEnvironmentUid() {
		return nil, nil, status.Error(codes.FailedPrecondition, "incomplete native handoff")
	}
	if err := matchPlacement(previous, record); err != nil {
		return nil, nil, err
	}
	next := proto.CloneOf(record)
	next.Placement.Environment = proto.CloneOf(req.GetDestination())
	next.Placement.EnvironmentUid = req.GetDestinationEnvironmentUid()
	next.PlacementGeneration = previous.PlacementGeneration + 1
	if next.PlacementGeneration <= 1 {
		return nil, nil, status.Error(codes.FailedPrecondition, "placement generation exhausted")
	}
	next.AdmissionFenced = false
	if record.PlacementExport {
		return next, nil, nil
	}
	return next, &sessionpb.Sealed{Cursor: ack.Cursor, IncarnationUid: &envSeal.IncarnationUID}, nil
}

func checkDelivery(guard *harnesshostpb.DeliveryGuard, record *retained.Record) error {
	if record.AdmissionFenced {
		return status.Error(codes.FailedPrecondition, "Session placement retired")
	}
	return matchPlacement(guard, record)
}

func matchPlacement(guard *harnesshostpb.DeliveryGuard, record *retained.Record) error {
	generation := record.PlacementGeneration
	if generation == 0 {
		generation = 1
	}
	if guard.GetPlacementGeneration() != generation ||
		guard.GetEnvironmentUid() == "" ||
		guard.GetEnvironmentUid() != sessionplacement.DestinationUID(record.GetPlacement().GetEnvironment(), record.GetPlacement().GetEnvironmentUid()) {
		return status.Error(codes.FailedPrecondition, "Session placement changed")
	}
	pin := guard.GetContinuation()
	if pin != nil && (pin.HarnessStoreUid == "" || pin.HarnessStoreUid != record.GetHarnessStoreUid() ||
		pin.Harness != record.GetPlacement().GetHarness() ||
		(pin.NativeSessionId != "" && pin.NativeSessionId != record.GetNativeSessionId())) {
		return status.Error(codes.FailedPrecondition, "original native Session unavailable")
	}
	return nil
}

func validateExecutionIdentity(identity *identitypb.Identity) error {
	if identity != nil && (identity.GetName() == "" || identity.GetUid() == "") {
		return errors.New("execution_identity must include a name and UID")
	}
	return nil
}

// compatibleExecutionIdentity is compatibleExecutionPrincipal for the Identity the Session executes as.
func compatibleExecutionIdentity(retained, incoming *identitypb.Identity) bool {
	if retained == nil {
		return incoming == nil
	}
	return incoming == nil || proto.Equal(retained, incoming)
}

func (r *Runtime) admit(ctx context.Context, guard *harnesshostpb.DeliveryGuard, id string, c *commandpb.Command) (entry *eventlogpb.EventEntry, resultErr error) {
	if c.CommandId == "" || c.Operation == nil {
		return nil, status.Error(codes.InvalidArgument, "command_id and operation required")
	}
	if v := c.GetInterruptTurn(); v != nil && v.TurnId == "" {
		return nil, status.Error(codes.InvalidArgument, "interrupt_turn.turn_id is required")
	}
	var lameduck bool
	if err := r.withSessionAdmission(ctx, false, nil, func() error {
		lameduck = !r.acceptingLocked()
		if err := r.changeAdmissionsLocked(1); err != nil {
			return err
		}
		r.idleSince = nil
		return nil
	}); err != nil {
		return nil, rpcError(err)
	}
	defer r.finishAdmission(&resultErr)
	exists, err := r.store.Exists(id)
	if err != nil {
		return nil, rpcError(err)
	}
	if !exists {
		return nil, status.Error(codes.NotFound, "no such session")
	}
	s, err := r.sessions.Wait(r.lifecycleContext, id)
	if err != nil {
		return nil, rpcError(err)
	}
	// Recheck after loading, under the same barrier as FenceSession. An RPC
	// that waited behind retirement cannot append to the journal.
	r.deliveryMu.RLock()
	defer r.deliveryMu.RUnlock()
	record, err := r.store.Read(id)
	if err != nil {
		return nil, rpcError(err)
	}
	if err := checkDelivery(guard, record); err != nil {
		return nil, err
	}
	entry, err = s.Admit(r.lifecycleContext, c, lameduck)
	return entry, rpcError(err)
}

func (r *Runtime) finishAdmission(resultErr *error) {
	r.mu.Lock()
	err := r.changeAdmissionsLocked(-1)
	r.mu.Unlock()
	r.changed()
	if err != nil {
		r.fail(err)
		*resultErr = status.Error(codes.Unavailable, errors.Join(*resultErr, err).Error())
	}
}

func (r *Runtime) submitInput(ctx context.Context, guard *harnesshostpb.DeliveryGuard, sessionID, commandID, text string) (*eventlogpb.EventEntry, error) {
	return r.admit(ctx, guard, sessionID, &commandpb.Command{CommandId: commandID, Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: text}}})
}

func (r *Runtime) changeModel(ctx context.Context, guard *harnesshostpb.DeliveryGuard, sessionID, commandID, model string) (*eventlogpb.EventEntry, error) {
	return r.admit(ctx, guard, sessionID, &commandpb.Command{CommandId: commandID, Operation: &commandpb.Command_ChangeModel{ChangeModel: &commandpb.ChangeModel{Model: model}}})
}

func (r *Runtime) changeReasoningEffort(ctx context.Context, guard *harnesshostpb.DeliveryGuard, sessionID, commandID, effort string) (*eventlogpb.EventEntry, error) {
	return r.admit(ctx, guard, sessionID, &commandpb.Command{CommandId: commandID, Operation: &commandpb.Command_ChangeReasoningEffort{ChangeReasoningEffort: &commandpb.ChangeReasoningEffort{Effort: effort}}})
}

func (r *Runtime) interruptTurn(ctx context.Context, guard *harnesshostpb.DeliveryGuard, sessionID, commandID, turnID string) (*eventlogpb.EventEntry, error) {
	return r.admit(ctx, guard, sessionID, &commandpb.Command{CommandId: commandID, Operation: &commandpb.Command_InterruptTurn{InterruptTurn: &commandpb.InterruptTurn{TurnId: turnID}}})
}

func rpcError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	switch {
	case errors.Is(err, journal.ErrCommandConflict):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, journal.ErrActiveTurnChanged):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, journal.ErrSealed):
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	return status.Error(codes.Unavailable, err.Error())
}

func (r *Runtime) acceptingLocked() bool {
	return r.admissionOpen && !r.closing && r.failureErr == nil && r.startupComplete && r.desired.Mode == lifecycle.Running
}

func (r *Runtime) authorizeSession(ctx context.Context, running bool) (lifecycle.EnvironmentDesired, error) {
	var expected lifecycle.EnvironmentDesired
	err := r.withSessionAdmission(ctx, running, nil, func() error { expected = r.desired; return nil })
	return expected, err
}

func (r *Runtime) withSessionAdmission(ctx context.Context, running bool, expected *lifecycle.EnvironmentDesired, admit func() error) error {
	return r.control.Admit(ctx, func(authorization *runtimecontrol.Authorization) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if err := r.authorizeSessionIdentityLocked(authorization, running); err != nil {
			return err
		}
		if expected != nil && r.desired != *expected {
			return status.Error(codes.Aborted, "environment lifecycle changed before reservation")
		}
		err := admit()
		r.changedLocked()
		return err
	})
}

func (r *Runtime) authorizeSessionIdentityLocked(authorization *runtimecontrol.Authorization, running bool) error {
	if r.closing || r.failureErr != nil || !r.startupComplete {
		return status.Error(codes.Unavailable, "environment Runtime is unavailable")
	}
	if running && !r.acceptingLocked() {
		return status.Error(codes.Aborted, "this Sandbox is quiesced")
	}
	if r.desired.Mode != lifecycle.Running && r.desired.Mode != lifecycle.Quiescing {
		return status.Error(codes.Unavailable, "environment is not serving Session calls")
	}
	if authorization.IncarnationUID() != r.desired.IncarnationUID {
		return status.Error(codes.Aborted, "control authorization does not match the active incarnation")
	}
	return nil
}

func (r *Runtime) authorizeSessionRead(ctx context.Context) error {
	return r.control.Admit(ctx, func(authorization *runtimecontrol.Authorization) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.authorizeSessionIdentityLocked(authorization, false)
	})
}
