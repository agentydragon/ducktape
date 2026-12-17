package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore/internal/contentdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
)

type contextCheckpoint struct {
	Head  string
	Count int
}

// A boundary is committed with the replacement and its answered call index.
// The original chain remains intact for explicit historical inspection.
type transcriptBoundary struct {
	Head         string   `json:"head"`
	Count        int      `json:"count"`
	TurnComplete bool     `json:"turn_complete,omitempty"`
	LateCalls    []string `json:"late_calls,omitempty"`
}

type nativeControl struct {
	Boundary          *transcriptBoundary     `json:"boundary,omitempty"`
	PendingEffort     *string                 `json:"pending_effort,omitempty"`
	ExecutionSnapshot *modelExecutionSnapshot `json:"execution_snapshot,omitempty"`
	SettledHead       string                  `json:"settled_head,omitempty"`
}

const contextRecordKind content.ContentKind = "sampler_context_record"

// A context node stores this reference pair when the native record has a source.
// Provider requests continue to point at the native content directly.
type storedContextRecord struct {
	NativeID content.ContentID     `json:"native_id"`
	Origin   protocol.RecordOrigin `json:"origin"`
}

func (r storedContextRecord) validate() error {
	if r.NativeID == "" || r.Origin.Kind == protocol.RecordOriginUnknown ||
		(r.Origin.SourceID == "") == (r.Origin.ObjectID == "") {
		return fmt.Errorf("invalid sourced context record: %w", protocol.ErrInvalid)
	}
	return nil
}

func newNativeContext(api protocol.APIStyle) (protocol.Context, error) {
	native, err := providerrequest.For(api)
	if err != nil {
		return nil, err
	}
	return native.NewContext(), nil
}

func (conversation *Conversation) storeContext(store *contentdb.Store, native protocol.Context, writeSources bool) (string, error) {
	if conversation.storedContexts == nil {
		conversation.storedContexts = map[protocol.Context]contextCheckpoint{}
	}
	base := conversation.storedContexts[native]
	records, err := native.RecordsFrom(base.Count)
	if err != nil {
		return "", err
	}
	ids := make([]content.ContentID, 0, len(records))
	for i, record := range records {
		id, err := providerrequest.StoreRecord(store, native.API(), record)
		if err != nil {
			return "", err
		}
		origin := native.OriginAt(base.Count + i)
		if writeSources && origin.Kind != protocol.RecordOriginUnknown {
			entry := storedContextRecord{NativeID: id, Origin: origin}
			if err := entry.validate(); err != nil {
				return "", err
			}
			id, err = content.PutJSON(store, contextRecordKind, entry)
			if err != nil {
				return "", err
			}
		}
		ids = append(ids, id)
	}
	count := base.Count
	if native == conversation.Transcript {
		count += conversation.boundary.Count
	}
	head, err := store.AppendContextIDs(native.API(), base.Head, count, ids)
	if err != nil {
		return "", err
	}
	conversation.storedContexts[native] = contextCheckpoint{Head: head, Count: native.RecordCount()}
	return head, nil
}

func (conversation *Conversation) contextControl(native protocol.Context) (json.RawMessage, error) {
	return json.Marshal(conversation.nativeControl(native))
}

func (conversation *Conversation) checkpointControl(native protocol.Context, head string) (json.RawMessage, error) {
	control := conversation.nativeControl(native)
	if native == conversation.Transcript && conversation.boundary.Head != "" {
		control.Boundary = &conversation.boundary
	}
	// Scope this proof to the immutable head that was inspected. Frozen provider
	// requests omit the proof, which is only needed by recovery writers.
	if calls, err := native.PendingCalls(); head != "" && err == nil && len(calls) == 0 {
		control.SettledHead = head
	}
	return json.Marshal(control)
}

func (conversation *Conversation) nativeControl(native protocol.Context) nativeControl {
	control := nativeControl{
		ExecutionSnapshot: conversation.executionSnapshots[native],
	}
	if c, ok := native.(*anthropic.Context); ok {
		control.PendingEffort = c.PendingEffort
	}
	return control
}

// ReadTranscript restores the complete original records at a previously read
// snapshot for historical inspection. Execution uses Conversation.Context.
func (s *Store) ReadTranscript(ctx context.Context, snapshot *Conversation) (protocol.Context, error) {
	native, err := newNativeContext(snapshot.API)
	if err != nil {
		return nil, err
	}
	err = s.transaction(ctx, "sampler.read_transcript", func(ctx context.Context, tx *sql.Tx) error {
		store := newContentDB(ctx, tx)
		ids, err := store.LoadTranscriptAfter(snapshot.ID, snapshot.API, snapshot.transcriptContextID, "", 0)
		if err != nil {
			return err
		}
		records, err := loadContextRecords(store, snapshot.API, ids)
		if err != nil {
			return err
		}
		return native.AppendContextRecords(records)
	})
	if err != nil {
		return nil, err
	}
	return native, nil
}

func (conversation *Conversation) loadNativeContext(ctx context.Context, tx *sql.Tx, store *contentdb.Store, id string, control json.RawMessage, tail bool) (protocol.Context, error) {
	defer store.MeasureReads()()
	var state nativeControl
	if len(control) > 0 {
		if err := json.Unmarshal(control, &state); err != nil {
			return nil, err
		}
	}
	var boundary transcriptBoundary
	if tail && state.Boundary != nil {
		boundary = *state.Boundary
		if boundary.Head == "" || boundary.Count <= 0 || len(conversation.activeControl) == 0 {
			return nil, fmt.Errorf("invalid transcript boundary: %w", protocol.ErrInvalid)
		}
		conversation.boundary = boundary
	}
	if tail && conversation.currentAdoptionID != "" {
		// A valid earlier prefix is still the wrong boundary. Compare the
		// compatibility control with the immutable proof before skipping calls.
		// An adoption of an empty transcript sealed no prefix and can acquire
		// a bootstrap checkpoint on a later settled write.
		var matches bool
		if err := tx.QueryRowContext(ctx, `SELECT transcript_sequence=0 OR
			(transcript_sequence=$3 AND transcript_context_id=$4 AND turn_complete=$5)
			FROM sampler_compaction_adoption WHERE conversation_id=$1 AND intent_id=$2`,
			conversation.ID, conversation.currentAdoptionID, boundary.Count, boundary.Head, boundary.TurnComplete).Scan(&matches); err != nil {
			return nil, err
		}
		if !matches {
			return nil, fmt.Errorf("transcript boundary disagrees with compaction adoption: %w", protocol.ErrInvalid)
		}
	}
	var ids []content.ContentID
	var err error
	if tail {
		ids, err = store.LoadTranscriptAfter(conversation.ID, conversation.API, id, boundary.Head, boundary.Count)
	} else {
		ids, err = store.LoadContext(id)
	}
	if err != nil {
		return nil, err
	}
	records, err := loadContextRecords(store, conversation.API, ids)
	if err != nil {
		return nil, err
	}
	native, err := newNativeContext(conversation.API)
	if err != nil {
		return nil, err
	}
	if boundary.Head != "" {
		if err := native.SetRecordOffset(boundary.Count); err != nil {
			return nil, err
		}
		// Responses retains repeated outputs as native tool results. Only seed
		// answered calls referenced by such outputs in this suffix.
		if len(boundary.LateCalls) > 0 {
			response, ok := native.(*responses.Context)
			if !ok {
				return nil, protocol.ErrInvalid
			}
			calls, err := archivedCalls(ctx, tx, conversation.ID, boundary.LateCalls)
			if err != nil {
				return nil, err
			}
			for _, id := range boundary.LateCalls {
				call, ok := calls[id]
				if !ok || call.SourceRecord > boundary.Count {
					return nil, protocol.ErrInvalid
				}
				if err := response.SeedAnsweredCall(call); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := native.AppendContextRecords(records); err != nil {
		return nil, err
	}
	if c, ok := native.(*anthropic.Context); ok {
		c.PendingEffort = state.PendingEffort
	}
	conversation.executionSnapshots[native] = state.ExecutionSnapshot
	conversation.storedContexts[native] = contextCheckpoint{Head: id, Count: native.RecordCount()}
	return native, nil
}

func settledContextHead(head string, control json.RawMessage) bool {
	var state nativeControl
	return head != "" && json.Unmarshal(control, &state) == nil && state.SettledHead == head
}

func (conversation *Conversation) recoveryContextsSettled() bool {
	return settledContextHead(conversation.transcriptContextID, conversation.transcriptControl) &&
		((conversation.activeContextID == "" && len(conversation.activeControl) == 0) ||
			settledContextHead(conversation.activeContextID, conversation.activeControl))
}

// appendSettledRecoveryNotice shares the immutable prefixes certified during
// checkpointing. Full context reads still verify the retained prefix content.
func (conversation *Conversation) appendSettledRecoveryNotice(store *contentdb.Store, parts []protocol.ContentPart) error {
	notice, err := newNativeContext(conversation.API)
	if err != nil {
		return err
	}
	if err := notice.AppendNotice(parts, protocol.RecordOrigin{}); err != nil {
		return err
	}
	records, err := notice.Records()
	if err != nil {
		return err
	}
	ids := make([]content.ContentID, 0, len(records))
	for _, record := range records {
		id, err := providerrequest.StoreRecord(store, conversation.API, record)
		if err != nil {
			return err
		}
		ids = append(ids, id)
	}
	appendNotice := func(head string, control json.RawMessage) (string, json.RawMessage, error) {
		if head == "" {
			return head, control, nil
		}
		count, err := store.ValidatedContextItemCount(conversation.API, head)
		if err != nil {
			return "", nil, err
		}
		next, err := store.AppendContextIDs(conversation.API, head, count, ids)
		if err != nil {
			return "", nil, err
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(control, &fields); err != nil {
			return "", nil, err
		}
		settledHead, err := json.Marshal(next)
		if err != nil {
			return "", nil, err
		}
		fields["settled_head"] = settledHead
		nextControl, err := json.Marshal(fields)
		return next, nextControl, err
	}
	transcript, transcriptControl, err := appendNotice(conversation.transcriptContextID, conversation.transcriptControl)
	if err != nil {
		return err
	}
	active, activeControl, err := appendNotice(conversation.activeContextID, conversation.activeControl)
	if err != nil {
		return err
	}
	conversation.transcriptContextID, conversation.transcriptControl = transcript, transcriptControl
	conversation.activeContextID, conversation.activeControl = active, activeControl
	return nil
}

// nativeContextReferences unwraps source-bearing entries. Bare native references
// are also valid and represent records with unknown origin.
func nativeContextReferences(store *contentdb.Store, ids []content.ContentID) ([]storedContextRecord, error) {
	if err := store.Prefetch(ids); err != nil {
		return nil, err
	}
	refs := make([]storedContextRecord, len(ids))
	for i, id := range ids {
		row, err := store.GetContent(id)
		if err != nil {
			return nil, err
		}
		if row.Kind != contextRecordKind {
			refs[i].NativeID = id
			continue
		}
		if err := json.Unmarshal(row.Payload, &refs[i]); err != nil {
			return nil, err
		}
		if err := refs[i].validate(); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

func loadContextRecords(store *contentdb.Store, api protocol.APIStyle, entries []content.ContentID) ([]protocol.ContextRecord, error) {
	refs, err := nativeContextReferences(store, entries)
	if err != nil {
		return nil, err
	}
	ids := make([]content.ContentID, len(refs))
	for i, ref := range refs {
		ids[i] = ref.NativeID
	}
	native, err := providerrequest.RestoreRecords(store, api, ids)
	if err != nil {
		return nil, err
	}
	records := make([]protocol.ContextRecord, len(refs))
	for i, ref := range refs {
		records[i] = protocol.ContextRecord{Native: native[i], Origin: ref.Origin}
	}
	return records, nil
}

func sameNativeContextRefs(store *contentdb.Store, left, right string) (bool, error) {
	load := func(head string) ([]storedContextRecord, error) {
		ids, err := store.LoadContext(head)
		if err != nil {
			return nil, err
		}
		return nativeContextReferences(store, ids)
	}
	first, err := load(left)
	if err != nil {
		return false, err
	}
	second, err := load(right)
	if err != nil {
		return false, err
	}
	if len(first) != len(second) {
		return false, nil
	}
	for i, ref := range first {
		if ref.NativeID != second[i].NativeID {
			return false, nil
		}
	}
	return true, nil
}

// sealTranscript runs after checkpointing the replacement, its environment
// and all queued notices. The index and boundary commit with the new heads.
// Only the next load starts at the boundary. This transaction's native
// objects still describe the window it originally loaded.
func (conversation *Conversation) sealTranscript(ctx context.Context, tx *sql.Tx) error {
	if conversation.transcriptContextID == "" {
		return nil
	}
	if err := conversation.ActiveContext.CheckSettled(); err != nil {
		return err
	}
	if err := archiveCalls(ctx, tx, conversation.ID, conversation.Transcript); err != nil {
		return err
	}
	control := conversation.nativeControl(conversation.Transcript)
	control.SettledHead = conversation.transcriptContextID
	control.Boundary = &transcriptBoundary{
		Head:         conversation.transcriptContextID,
		Count:        conversation.boundary.Count + conversation.Transcript.RecordCount(),
		TurnComplete: conversation.TurnComplete(),
	}
	wire, err := json.Marshal(control)
	if err != nil {
		return err
	}
	conversation.transcriptControl = wire
	return nil
}
