package protocol

import (
	"slices"
	"sync"
	"testing"
)

func TestRecordTailSnapshots(t *testing.T) {
	// The normal path takes a snapshot before every new record. Count backing
	// array changes, independent of the machine's allocator and timing.
	var records []int
	var tail RecordTail[int]
	moves := 0
	for i := range 4096 {
		next := tail
		extended := next.Append(records, i)
		if len(records) > 0 && &records[0] != &extended[0] {
			moves++
		}
		records, tail = extended, next
	}
	if moves >= 64 {
		t.Fatalf("%d prefix copies during 4096 appends", moves)
	}

	// Branch at a position with spare capacity. Exactly one branch can use it.
	for len(records) == cap(records) {
		records = tail.Append(records, len(records))
	}
	var wg sync.WaitGroup
	branches := make([][]int, 16)
	for i := range branches {
		wg.Go(func() {
			fork := tail
			branches[i] = fork.Append(records, i)
		})
	}
	shared := 0
	wg.Wait()
	for i, branch := range branches {
		if !slices.Equal(branch[:len(records)], records) || branch[len(records)] != i {
			t.Fatalf("snapshot %d overwritten", i)
		}
		if &records[0] == &branch[0] {
			shared++
		}
	}
	if shared != 1 {
		t.Fatalf("%d sibling writers shared spare capacity, want 1", shared)
	}
}

func TestCallIndexSnapshots(t *testing.T) {
	var calls CallIndex
	a := ToolInvocation{CallID: "a", SourceRecord: 1}
	b := ToolInvocation{CallID: "b", SourceRecord: 2}
	c := ToolInvocation{CallID: "c", SourceRecord: 3}
	for _, call := range []ToolInvocation{a, b, c} {
		if !calls.Add(call) {
			t.Fatalf("rejected new call %v", call)
		}
	}
	fork := calls
	if !fork.Answer("b", 4) || fork.Answer("b", 5) || fork.Add(b) {
		t.Fatal("duplicate result or repeated call ID accepted")
	}
	if got, at, ok := fork.Lookup("b"); !ok || got != b || at != 4 {
		t.Fatalf("first answer missing, got %v at %d", got, at)
	}
	if !slices.Equal(fork.Pending(), []ToolInvocation{a, c}) {
		t.Fatal("out-of-order answer changed pending order")
	}
	fork.Pending()[0] = c
	if fork.Pending()[0] != a {
		t.Fatal("caller's pending slice mutated index")
	}
	if !slices.Equal(calls.Pending(), []ToolInvocation{a, b, c}) || !calls.Answer("b", 6) {
		t.Fatal("fork's answer mutated the original index")
	}
}

func TestCallsAfterIncludesNewAnswersAndExcludesArchivedCalls(t *testing.T) {
	var index CallIndex
	old := ToolInvocation{CallID: "old", SourceRecord: 3}
	a := ToolInvocation{CallID: "a", SourceRecord: 11}
	b := ToolInvocation{CallID: "b", SourceRecord: 11}
	if !index.SeedAnswered(old) || !index.Add(a) || !index.Add(b) {
		t.Fatal("could not set up calls")
	}
	before := index
	if !index.Answer("b", 2) {
		t.Fatal("answer failed")
	}
	for _, snapshot := range []CallIndex{before, index} {
		for _, after := range []int{0, 10} {
			got := slices.Collect(snapshot.CallsAfter(after))
			if len(got) != 2 || !slices.Contains(got, a) || !slices.Contains(got, b) {
				t.Fatalf("calls after %d: %v", after, got)
			}
		}
		if got := slices.Collect(snapshot.CallsAfter(11)); len(got) != 0 {
			t.Fatalf("returned calls at the boundary: %v", got)
		}
	}
}
