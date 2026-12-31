package claude

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/harness"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/testing/adaptertest"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
)

const (
	reasoning     = eventpb.ItemKind_ITEM_KIND_REASONING
	assistantText = eventpb.ItemKind_ITEM_KIND_ASSISTANT_TEXT
	toolCall      = eventpb.ItemKind_ITEM_KIND_TOOL_CALL
	absent        = eventpb.RecoveryDisposition_RECOVERY_DISPOSITION_ABSENT
	retained      = eventpb.RecoveryDisposition_RECOVERY_DISPOSITION_RETAINED
	revised       = eventpb.RecoveryDisposition_RECOVERY_DISPOSITION_REVISED
	unknown       = eventpb.RecoveryDisposition_RECOVERY_DISPOSITION_UNKNOWN
)

func thinkingBlock(text string) string {
	return fmt.Sprintf(`{"type":"thinking","thinking":%q,"signature":"sig_test"}`, text)
}

func textBlock(text string) string { return fmt.Sprintf(`{"type":"text","text":%q}`, text) }

func toolUseBlock(id, command string) string {
	return fmt.Sprintf(`{"type":"tool_use","id":%q,"name":"Bash","input":{"command":%q}}`, id, command)
}

func nativeFrame(direction eventpb.Direction, line string) *eventlogpb.EventEntry {
	return &eventlogpb.EventEntry{Event: &eventpb.Event{Observation: &eventpb.Event_Native{Native: &eventpb.Native{Direction: direction, Line: line}}}}
}

func assistantFrame(messageID string, block string) *eventlogpb.EventEntry {
	return nativeFrame(eventpb.Direction_DIRECTION_FROM_HARNESS, fmt.Sprintf(`{"type":"assistant","message":{"id":%q,"content":[%s]}}`, messageID, block))
}

func transcriptEntry(kind, uuid, parent string, sidechain bool, message string) string {
	parentJSON := "null"
	if parent != "" {
		parentJSON = strconv.Quote(parent)
	}
	return fmt.Sprintf(`{"type":%q,"uuid":%q,"parentUuid":%s,"isSidechain":%t,"message":%s}`, kind, uuid, parentJSON, sidechain, message)
}

func userEntry(uuid, parent, content string) string {
	return transcriptEntry("user", uuid, parent, false, fmt.Sprintf(`{"role":"user","content":%s}`, content))
}

func assistantEntry(uuid, parent, messageID, block string) string {
	return transcriptEntry("assistant", uuid, parent, false, fmt.Sprintf(`{"role":"assistant","id":%q,"content":[%s]}`, messageID, block))
}

func writeTranscript(t *testing.T, directory, project string, lines ...string) {
	t.Helper()
	path := filepath.Join(directory, "claude", "projects", project, "native-test.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func reconcile(t *testing.T, host *adaptertest.Host, resumed bool) *eventpb.ConversationReconciled {
	t.Helper()
	report, err := New(host, harness.LaunchConfig{Binary: "/bin/false"}).Reconcile(context.Background(), "turn-root", resumed)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func assertDispositions(t *testing.T, report *eventpb.ConversationReconciled, want map[string]eventpb.RecoveryDisposition) {
	t.Helper()
	got := make(map[string]eventpb.RecoveryDisposition)
	for _, item := range report.Items {
		got[item.ItemId] = item.Disposition
	}
	if !maps.Equal(got, want) {
		t.Fatalf("dispositions = %v, want %v", got, want)
	}
}

func liveThinkingHost() *adaptertest.Host {
	host := adaptertest.NewHost()
	host.JournalState.Items = map[string]harness.ObservedItem{
		"msg_alone#0": {ItemID: "msg_alone#0", Kind: reasoning, Text: "alone", Completed: true},
		"msg_text#0":  {ItemID: "msg_text#0", Kind: reasoning, Text: "beside text", Completed: true},
		"msg_text#1":  {ItemID: "msg_text#1", Kind: assistantText, Text: "partial", Completed: true},
	}
	host.JournalState.Events = []*eventlogpb.EventEntry{
		assistantFrame("msg_alone", thinkingBlock("alone")),
		assistantFrame("msg_text", thinkingBlock("beside text")),
		assistantFrame("msg_text", textBlock("partial")),
		// Frames to the harness never decide what Claude wrote, even when they do not parse.
		nativeFrame(eventpb.Direction_DIRECTION_TO_HARNESS, "not a Claude frame"),
	}
	return host
}

func TestLiveReconcileKeepsThinkingOnlyBesideAnotherBlockOfItsMessage(t *testing.T) {
	host := liveThinkingHost()
	host.JournalState.Items["msg_tool#0"] = harness.ObservedItem{ItemID: "msg_tool#0", Kind: reasoning, Text: "beside a tool", Completed: true}
	host.JournalState.Items["toolu_running"] = harness.ObservedItem{ItemID: "toolu_running", Kind: toolCall, Arguments: `{"command":"true"}`}
	host.JournalState.Items["msg_unwritten#0"] = harness.ObservedItem{ItemID: "msg_unwritten#0", Kind: assistantText, Text: "never written"}
	host.JournalState.Events = append(host.JournalState.Events,
		assistantFrame("msg_tool", thinkingBlock("beside a tool")),
		assistantFrame("msg_tool", toolUseBlock("toolu_running", "true")),
	)
	assertDispositions(t, reconcile(t, host, false), map[string]eventpb.RecoveryDisposition{
		"msg_alone#0":     absent,
		"msg_text#0":      retained,
		"msg_text#1":      retained,
		"msg_tool#0":      retained,
		"toolu_running":   unknown,
		"msg_unwritten#0": absent,
	})
}

func TestLiveReconcileCannotDecideUnansweredThinkingWhenAFrameDoesNotParse(t *testing.T) {
	for _, test := range []struct{ name, line string }{
		{"not JSON", `{"type":"assistant"`},
		{"malformed block", `{"type":"assistant","message":{"id":"msg_other","content":[{"type":"tool_use","name":"Bash","input":{}}]}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			host := liveThinkingHost()
			host.JournalState.Events = append(host.JournalState.Events, nativeFrame(eventpb.Direction_DIRECTION_FROM_HARNESS, test.line))
			assertDispositions(t, reconcile(t, host, false), map[string]eventpb.RecoveryDisposition{
				"msg_alone#0": unknown,
				"msg_text#0":  retained,
				"msg_text#1":  retained,
			})
		})
	}
}

func resumedHost(t *testing.T) *adaptertest.Host {
	host := adaptertest.NewHost()
	host.SessionState.Directory = t.TempDir()
	host.SessionState.NativeSessionID = "native-test"
	return host
}

func TestResumedReconcileComparesWithTheMainTranscriptChain(t *testing.T) {
	host := resumedHost(t)
	writeTranscript(t, host.SessionState.Directory, "project-test",
		`{"type":"summary","summary":"test summary","leafUuid":"a4"}`,
		userEntry("u1", "", `"hello"`),
		// A retried response leaves its first attempt off the chain.
		assistantEntry("abandoned", "u1", "msg_abandoned", textBlock("abandoned")),
		assistantEntry("a1", "u1", "msg_1", thinkingBlock("first thought")),
		assistantEntry("a2", "a1", "msg_1", toolUseBlock("toolu_done", "true")),
		`{"type":"system","subtype":"informational","uuid":"sys","parentUuid":"a2","isSidechain":false}`,
		userEntry("u2", "sys", `[{"type":"tool_result","tool_use_id":"toolu_done","content":"ok"}]`),
		assistantEntry("a3", "u2", "msg_2", thinkingBlock("answer thought")),
		assistantEntry("a4", "a3", "msg_2", textBlock("final answer")),
		userEntry("u3", "a4", `"next"`),
		// A tool killed before its result: Claude drops the call and the thinking left alone in its message.
		assistantEntry("a5", "u3", "msg_3", thinkingBlock("killed thought")),
		assistantEntry("a6", "a5", "msg_3", toolUseBlock("toolu_killed", "sleep 60")),
		// A subagent's sidechain written last is not the conversation's leaf.
		transcriptEntry("assistant", "side", "u1", true, fmt.Sprintf(`{"role":"assistant","id":"msg_side","content":[%s]}`, textBlock("side"))),
	)
	host.JournalState.Items = map[string]harness.ObservedItem{
		"msg_abandoned#0": {ItemID: "msg_abandoned#0", Kind: assistantText, Text: "abandoned", Completed: true},
		"msg_1#0":         {ItemID: "msg_1#0", Kind: reasoning, Text: "first thought", Completed: true},
		"toolu_done":      {ItemID: "toolu_done", Kind: toolCall, Arguments: `{ "command": "true" }`, Output: "ok", Completed: true},
		"msg_2#0":         {ItemID: "msg_2#0", Kind: reasoning, Text: "answer thought", Completed: true},
		"msg_2#1":         {ItemID: "msg_2#1", Kind: assistantText, Text: "final"},
		"msg_3#0":         {ItemID: "msg_3#0", Kind: reasoning, Text: "killed thought", Completed: true},
		"toolu_killed":    {ItemID: "toolu_killed", Kind: toolCall, Arguments: `{"command":"sleep 60"}`},
	}
	report := reconcile(t, host, true)
	assertDispositions(t, report, map[string]eventpb.RecoveryDisposition{
		"msg_abandoned#0": absent,
		"msg_1#0":         retained,
		"toolu_done":      retained,
		"msg_2#0":         retained,
		"msg_2#1":         revised,
		"msg_3#0":         absent,
		"toolu_killed":    absent,
	})
	for _, item := range report.Items {
		if item.ItemId == "msg_2#1" && item.Replacement.GetText() != "final answer" {
			t.Fatalf("revised text = %v", item.Replacement)
		}
	}
}

func TestResumedReconcileCannotCompareWithAnUnusableTranscript(t *testing.T) {
	for _, test := range []struct {
		name     string
		projects []string
		lines    []string
	}{
		{name: "missing"},
		{name: "two transcripts", projects: []string{"project-a", "project-b"}, lines: []string{userEntry("u1", "", `"hello"`)}},
		{name: "compacted", projects: []string{"project-test"}, lines: []string{
			userEntry("u1", "", `"hello"`),
			`{"type":"system","subtype":"compact_boundary","uuid":"boundary","parentUuid":null,"isSidechain":false}`,
			userEntry("u2", "boundary", `"after"`),
		}},
		{name: "cycle", projects: []string{"project-test"}, lines: []string{
			assistantEntry("a1", "a2", "msg_1", textBlock("one")),
			assistantEntry("a2", "a1", "msg_2", textBlock("two")),
		}},
		{name: "missing parent", projects: []string{"project-test"}, lines: []string{assistantEntry("a1", "gone", "msg_1", textBlock("one"))}},
		{name: "unparsed line", projects: []string{"project-test"}, lines: []string{userEntry("u1", "", `"hello"`), "not JSON"}},
		{name: "malformed block", projects: []string{"project-test"}, lines: []string{
			userEntry("u1", "", `"hello"`),
			assistantEntry("a1", "u1", "msg_1", `{"type":"tool_use","name":"Bash","input":{}}`),
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			host := resumedHost(t)
			for _, project := range test.projects {
				writeTranscript(t, host.SessionState.Directory, project, test.lines...)
			}
			host.JournalState.Items = map[string]harness.ObservedItem{"msg_1#0": {ItemID: "msg_1#0", Kind: reasoning, Text: "thought", Completed: true}}
			assertDispositions(t, reconcile(t, host, true), map[string]eventpb.RecoveryDisposition{"msg_1#0": unknown})
		})
	}
}
