package protocol

import (
	"iter"
	"slices"
	"sync/atomic"

	iradix "github.com/hashicorp/go-immutable-radix/v2"
)

// RecordTail lets snapshots share an immutable record prefix. Copy it by value
// together with the slice and route all appends through Append. Only one branch
// may extend into the spare capacity. Sibling writers copy the prefix instead.
// A nil claim also protects slices constructed outside Append (e.g. compaction).
type RecordTail[T any] struct {
	claimed *atomic.Bool
}

func (tail *RecordTail[T]) Append(records []T, added ...T) []T {
	if len(added) == 0 {
		return records
	}
	if len(added) <= cap(records)-len(records) && (tail.claimed == nil || tail.claimed.Swap(true)) {
		records = slices.Clip(records)
	}
	records = append(records, added...)
	tail.claimed = nil
	if len(records) < cap(records) {
		tail.claimed = new(atomic.Bool)
	}
	return records
}

// CallIndex keeps lookup and pending-call checks independent of the settled
// transcript size. Copying the value creates an independent snapshot. The
// immutable tree shares untouched paths and only open calls need ordering.
type CallIndex struct {
	byID              *iradix.Tree[indexedCall]
	maxAnsweredSource int
	pending           []ToolInvocation
	tail              RecordTail[ToolInvocation]
}

type indexedCall struct {
	call       ToolInvocation
	answeredAt int
}

// An archived answer precedes every retained record.
const archivedAnswer = -1

// Lookup returns the local position of the first output (zero if pending, negative if archived).
func (index CallIndex) Lookup(id string) (ToolInvocation, int, bool) {
	if index.byID == nil {
		return ToolInvocation{}, 0, false
	}
	entry, ok := index.byID.Get([]byte(id))
	return entry.call, entry.answeredAt, ok
}

func (index CallIndex) Find(id string) (ToolInvocation, error) {
	call, answeredAt, ok := index.Lookup(id)
	if !ok || answeredAt == archivedAnswer {
		return ToolInvocation{}, ErrMissing
	}
	return call, nil
}

// CallsAfter normally checks just the pending calls in a new model reply.
// Archival and batches containing both calls and answers need the full index.
func (index CallIndex) CallsAfter(after int) iter.Seq[ToolInvocation] {
	return func(yield func(ToolInvocation) bool) {
		if index.maxAnsweredSource <= after {
			for _, call := range index.pending {
				if call.SourceRecord > after && !yield(call) {
					return
				}
			}
			return
		}
		if index.byID != nil {
			index.byID.Root().Walk(func(_ []byte, entry indexedCall) bool {
				return entry.answeredAt != archivedAnswer && entry.call.SourceRecord > after && !yield(entry.call)
			})
		}
	}
}

func (index CallIndex) Pending() []ToolInvocation { return slices.Clone(index.pending) }
func (index CallIndex) HasPending() bool          { return len(index.pending) != 0 }

// Add rejects duplicate IDs even when the earlier call has already been answered.
func (index *CallIndex) Add(call ToolInvocation) bool {
	if !index.insert(indexedCall{call: call}) {
		return false
	}
	index.pending = index.tail.Append(index.pending, call)
	return true
}

// SeedAnswered makes the call available to output validation through Lookup.
// It remains outside the retained calls and can never become pending.
func (index *CallIndex) SeedAnswered(call ToolInvocation) bool {
	return index.insert(indexedCall{call: call, answeredAt: archivedAnswer})
}

func (index *CallIndex) insert(entry indexedCall) bool {
	if index.byID == nil {
		index.byID = iradix.New[indexedCall]()
	}
	tree, _, duplicate := index.byID.Insert([]byte(entry.call.CallID), entry)
	if duplicate {
		return false
	}
	index.byID = tree
	return true
}

// Answer records the one-based position of the first result. The caller
// decides whether later results are permitted by the provider.
func (index *CallIndex) Answer(id string, record int) bool {
	call, answeredAt, ok := index.Lookup(id)
	if !ok || answeredAt != 0 {
		return false
	}
	index.maxAnsweredSource = max(index.maxAnsweredSource, call.SourceRecord)
	index.byID, _, _ = index.byID.Insert([]byte(id), indexedCall{call: call, answeredAt: record})
	pos := slices.Index(index.pending, call)
	if pos == 0 {
		index.pending = index.pending[1:]
	} else {
		index.pending = slices.Delete(slices.Clone(index.pending), pos, pos+1)
		index.tail = RecordTail[ToolInvocation]{}
	}
	if len(index.pending) == 0 {
		index.pending = nil
		index.tail = RecordTail[ToolInvocation]{}
	}
	return true
}
