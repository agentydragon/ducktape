package reader

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
)

func TestAFeedOpensFromUpsertsAndKeepsChangesThroughACheckpoint(t *testing.T) {
	record := func(name, uid string) *resource[string] {
		return &resource[string]{identity: &policypb.PolicyResourceIdentity{Namespace: "test-policies", Name: name, Uid: uid}, value: name}
	}
	frames := []frame[string]{
		{upsert: record("test-a", "uid-a")},
		{complete: true},
		{upsert: record("test-b", "uid-b")},
		{complete: true},
	}
	next := func() (frame[string], error) {
		if len(frames) == 0 {
			return frame[string]{}, io.EOF
		}
		f := frames[0]
		frames = frames[1:]
		return f, nil
	}
	var calls []string
	handlers := []changes[string]{{
		put:    func(name string) { calls = append(calls, "put "+name) },
		remove: func(name string) { calls = append(calls, "remove "+name) },
		snapshot: func(upserts, removed []string) {
			calls = append(calls, fmt.Sprintf("snapshot %v %v", upserts, removed))
		},
	}}
	// test-gone is from an earlier stream: the opening upserts replace it.
	current := map[string]string{"test-gone": "uid-gone"}
	completions := 0
	if err := followFeed(next, "test-policies", current, handlers, func() { completions++ }); !errors.Is(err, io.EOF) {
		t.Fatalf("feed ended with %v, want the stream's end", err)
	}
	if want := []string{"snapshot [test-a] [test-gone]", "put test-b"}; !slices.Equal(calls, want) {
		t.Fatalf("handler calls = %q, want %q", calls, want)
	}
	if completions != 1 {
		t.Fatalf("completed %d times, want once", completions)
	}
	if want := map[string]string{"test-a": "uid-a", "test-b": "uid-b"}; !maps.Equal(current, want) {
		t.Fatalf("current = %v, want %v", current, want)
	}
}
