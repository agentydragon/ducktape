package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/jsonrpc"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/harness"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/harnesses/codex/protocol"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
)

// Codex history is a display projection. The paginated contract preserves the tested visible
// items; legacy history loses identities and calls. Never fall back to private Codex storage.
// See agentplane/debug/codex_app_server_history_apis.md for the real-binary characterization.
type codexHistorySnapshot struct {
	items map[string]protocol.ThreadItemEntry
	err   error
}

// RecoverInputs uses Codex's public history to resolve a lost native reply.
// A client ID directly identifies the original command; old null-ID items are
// deliberately not matched by text, since an earlier identical input may have
// been queued and drained after a later request was recorded.
func (a *codexAdapter) RecoverInputs(ctx context.Context) error {
	requests, err := a.host.Journal().PendingNativeRequests(ctx)
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, request := range requests {
		if request.Kind != harness.CodexTurnStart {
			continue
		}
		for _, record := range request.Commands {
			if record.TerminalCursor == nil && record.Command.GetSubmitInput() != nil {
				ids[record.Command.GetCommandId()] = true
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	a.mu.Lock()
	threadID, mode := a.threadID, a.historyMode
	a.mu.Unlock()
	if threadID == "" || mode == nil || *mode != protocol.Paginated {
		return fmt.Errorf("Codex input recovery requires paginated thread history")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	type candidate struct {
		item   json.RawMessage
		turn   string
		source uint64
	}
	candidates := map[string]candidate{}
	duplicates := map[string]bool{}
	// Keep raw input items for confirmInputItem, the same decoder used for live notifications.
	err = a.walkHistoryPages(ctx, threadID, nil, func(raw json.RawMessage, source uint64) (*string, error) {
		var page struct {
			Data []struct {
				TurnID string          `json:"turnId"`
				Item   json.RawMessage `json:"item"`
			} `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		if page.Data == nil {
			return nil, fmt.Errorf("missing Codex input history page data")
		}
		for _, entry := range page.Data {
			var item struct {
				Type     string  `json:"type"`
				ID       string  `json:"id"`
				ClientID *string `json:"clientId"`
			}
			if err := json.Unmarshal(entry.Item, &item); err != nil || entry.TurnID == "" || item.ID == "" {
				return nil, fmt.Errorf("invalid Codex input history item")
			}
			if item.Type == "contextCompaction" {
				return nil, fmt.Errorf("Codex input history contains a compaction barrier")
			}
			if item.Type == "userMessage" && item.ClientID != nil && ids[*item.ClientID] {
				if _, exists := candidates[*item.ClientID]; exists {
					duplicates[*item.ClientID] = true
				}
				candidates[*item.ClientID] = candidate{item: entry.Item, turn: entry.TurnID, source: source}
			}
		}
		return page.NextCursor, nil
	})
	if err != nil {
		return err
	}
	// A later page can invalidate an earlier match. Publish only after the complete scan.
	for id, item := range candidates {
		if duplicates[id] {
			continue
		}
		turn, err := json.Marshal(item.turn)
		if err != nil {
			return err
		}
		if err := a.confirmInputItem(ctx, item.item, turn, []uint64{item.source}); err != nil {
			return err
		}
	}
	return nil
}

func (a *codexAdapter) Reconcile(ctx context.Context, turnID string, resumed bool) (*eventpb.ConversationReconciled, error) {
	a.historyMu.Lock()
	defer a.historyMu.Unlock()
	observed, err := a.host.Journal().ObservedItems(ctx, turnID)
	if err != nil {
		return nil, err
	}
	if len(observed) == 0 {
		return &eventpb.ConversationReconciled{TurnId: turnID}, nil
	}
	a.mu.Lock()
	mode := a.historyMode
	a.mu.Unlock()
	if mode == nil || *mode != protocol.Paginated {
		return harness.UnknownReport(turnID, observed, "Codex continuation requires paginated history"), nil
	}
	snapshot := a.resumedHistory
	if !resumed || snapshot == nil {
		turns := []string{turnID}
		if resumed {
			turns, err = a.host.Journal().RecoveryTurns(ctx)
			if err != nil {
				return nil, err
			}
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		snapshot = a.readHistory(ctx, turns)
		if resumed {
			a.resumedHistory = snapshot
		}
	}
	if snapshot.err != nil {
		return harness.UnknownReport(turnID, observed, "cannot establish Codex continuation: "+snapshot.err.Error()), nil
	}
	report := &eventpb.ConversationReconciled{TurnId: turnID}
	for _, id := range slices.Sorted(maps.Keys(observed)) {
		item := observed[id]
		if item.Kind != eventpb.ItemKind_ITEM_KIND_ASSISTANT_TEXT && item.Kind != eventpb.ItemKind_ITEM_KIND_REASONING &&
			(item.Kind != eventpb.ItemKind_ITEM_KIND_TOOL_CALL || item.ToolName != "commandExecution") {
			report.Items = append(report.Items, harness.UnknownItem(id, "unsupported Codex continuation item: "+item.ToolName))
			continue
		}
		saved, ok := snapshot.items[id]
		if !ok {
			// A command may have run without a durable model-facing result. A missing display
			// item cannot prove that its synthetic interruption output is absent from context.
			if item.Kind == eventpb.ItemKind_ITEM_KIND_TOOL_CALL {
				report.Items = append(report.Items, harness.UnknownItem(id, "Codex history does not establish the tool continuation"))
			} else {
				report.Items = append(report.Items, harness.CompareItem(item, nil))
			}
			continue
		}
		recovered := item
		valid := true
		switch {
		case item.Kind == eventpb.ItemKind_ITEM_KIND_ASSISTANT_TEXT && saved.Item.Type == protocol.ThreadItemTypeAgentMessage && saved.Item.Text != nil:
			recovered.Text = *saved.Item.Text
		case item.Kind == eventpb.ItemKind_ITEM_KIND_REASONING && saved.Item.Type == protocol.ThreadItemTypeReasoning:
			recovered.Text = strings.Join(saved.Item.Summary, "\n")
		case item.Kind == eventpb.ItemKind_ITEM_KIND_TOOL_CALL && saved.Item.Type == protocol.ThreadItemTypeCommandExecution:
			native := saved.Item
			if !item.Completed || native.Status == nil || *native.Status != "completed" ||
				native.AggregatedOutput == nil || native.Command == nil || native.Cwd == nil {
				valid = false
				break
			}
			arguments, err := json.Marshal(map[string]string{"command": *native.Command, "cwd": *native.Cwd})
			if err != nil {
				return nil, err
			}
			recovered.Arguments = string(arguments)
			recovered.Output = *native.AggregatedOutput
		default:
			valid = false
		}
		if !valid {
			report.Items = append(report.Items, harness.UnknownItem(id, "Codex history does not establish this item's model continuation"))
		} else {
			report.Items = append(report.Items, harness.CompareItem(item, &recovered))
		}
	}
	return report, nil
}

// Read only turns selected by the Runtime's recovery window, plus owners of items that finish in a
// later turn. One snapshot serves all turns in a resume, including any compaction barrier in that
// window. Later turns with no observed items still need a compaction check when validating earlier
// items. The stdout reader remains free to deliver these replies.
func (a *codexAdapter) readHistory(ctx context.Context, turns []string) *codexHistorySnapshot {
	snapshot := &codexHistorySnapshot{items: make(map[string]protocol.ThreadItemEntry)}
	owners := make(map[string]bool)
	hasObserved := false
	for _, turn := range turns {
		observed, err := a.host.Journal().ObservedItems(ctx, turn)
		if err != nil {
			snapshot.err = err
			return snapshot
		}
		owners[turn] = true
		if len(observed) != 0 {
			hasObserved = true
		}
		for _, item := range observed {
			if item.TurnID != "" {
				owners[item.TurnID] = true
			}
		}
	}
	if !hasObserved {
		return snapshot
	}
	for _, turn := range slices.Sorted(maps.Keys(owners)) {
		if err := a.readTurnHistory(ctx, turn, snapshot.items); err != nil {
			snapshot.err = err
			return snapshot
		}
	}
	return snapshot
}

func (a *codexAdapter) readTurnHistory(ctx context.Context, turnID string, items map[string]protocol.ThreadItemEntry) error {
	a.mu.Lock()
	threadID := a.threadID
	a.mu.Unlock()
	return a.walkHistoryPages(ctx, threadID, &turnID, func(raw json.RawMessage, _ uint64) (*string, error) {
		var page protocol.ThreadItemsListResponse
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		if page.Data == nil {
			return nil, fmt.Errorf("missing Codex history page data")
		}
		for _, entry := range page.Data {
			if entry.TurnID != turnID || entry.Item.ID == "" {
				return nil, fmt.Errorf("invalid Codex history item scope or identity")
			}
			if entry.Item.Type == protocol.ContextCompaction {
				return nil, fmt.Errorf("Codex compacted the recovery window; display history does not establish model continuation")
			}
			if _, exists := items[entry.Item.ID]; exists {
				return nil, fmt.Errorf("duplicate Codex history item %q", entry.Item.ID)
			}
			items[entry.Item.ID] = entry
		}
		return page.NextCursor, nil
	})
}

// walkHistoryPages follows opaque cursors on one thread or one turn. The reader handles
// its own item schema and returns the next cursor. A nil cursor ends a complete scan.
func (a *codexAdapter) walkHistoryPages(
	ctx context.Context, threadID string, turnID *string,
	read func(json.RawMessage, uint64) (*string, error),
) error {
	limit := int64(100) // The pinned server's maximum.
	params := protocol.ThreadItemsListParams{ThreadID: threadID, TurnID: turnID, Limit: &limit}
	cursors := make(map[string]bool)
	for {
		frame, source, err := a.requestEvidence(ctx, jsonrpc.Request[any]{ID: a.nextID(), Method: "thread/items/list", Params: params})
		if err != nil {
			return err
		}
		if err := codexResponseError(frame); err != nil {
			return err
		}
		next, err := read(frame.Result, source)
		if err != nil || next == nil {
			return err
		}
		if *next == "" || cursors[*next] {
			return fmt.Errorf("invalid or repeated Codex history cursor")
		}
		cursors[*next] = true
		params.Cursor = &protocol.ThreadItemsListCursor{String: next}
	}
}
