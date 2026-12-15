package storage

import (
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/testing/spans"
)

func rangeBounds(input []*historypb.CursorRange) [][2]uint64 {
	var ranges [][2]uint64
	for _, cursorRange := range input {
		ranges = append(ranges, [2]uint64{cursorRange.First, cursorRange.Last})
	}
	return ranges
}

func textSpan(chunks ...string) *spans.Span { return spans.ClaudeText(chunks, spans.TextOptions{}) }

func reasoningSpanWithStderr() *spans.Span {
	span := spans.CodexReasoning([][]string{{"Hel", "lo"}})
	completion := span.Entries[len(span.Entries)-1]
	span.Entries = span.Entries[:len(span.Entries)-1]
	// Stdout and stderr can interleave before the Environment Runtime projects the completion.
	span.Stderr("test harness diagnostic")
	span.Derived(completion.GetEvent().GetSourceSequences(), completion.GetEvent())
	return span
}
