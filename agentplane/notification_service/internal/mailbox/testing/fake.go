// Package mailboxtesting provides a fake Session Dispatcher mailbox for tests of event sources.
package mailboxtesting

import (
	"context"
	"slices"
	"sync"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc"
)

// Fake records the events appended to Session mailboxes and refuses them when told to.
type Fake struct {
	mu       sync.Mutex
	appended []*dispatcherpb.AppendMailboxEntryRequest
	err      error
	// AfterAppend, if set, runs after each accepted append, as if something the source depends on changed while it
	// was appending a page.
	AfterAppend func()
}

func (f *Fake) AppendMailboxEntry(_ context.Context, in *dispatcherpb.AppendMailboxEntryRequest, _ ...grpc.CallOption) (*dispatcherpb.AppendMailboxEntryResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.appended = append(f.appended, in)
	if f.AfterAppend != nil {
		f.AfterAppend()
	}
	return &dispatcherpb.AppendMailboxEntryResponse{}, nil
}

// Requests are the appends accepted so far, in order.
func (f *Fake) Requests() []*dispatcherpb.AppendMailboxEntryRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*dispatcherpb.AppendMailboxEntryRequest(nil), f.appended...)
}

// Fail makes every later append fail with err; nil makes them succeed again.
func (f *Fake) Fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// Entry is what the Session Dispatcher stores for the appends of one event: the first payload, and every
// subscription that appended it.
type Entry struct {
	SessionID, Provider, SourceEventKey string
	SubscriptionIDs                     []string
	Payload                             []byte
}

// Entries are the appended events as the Dispatcher stores them: an append of a key already stored adds its
// subscriptions to the entry and stores nothing new.
func (f *Fake) Entries() []Entry {
	var entries []Entry
	index := map[[3]string]int{}
	for _, request := range f.Requests() {
		event := request.GetEvent()
		key := [3]string{request.GetSessionId(), event.GetProvider(), event.GetSourceEventKey()}
		i, seen := index[key]
		if !seen {
			i = len(entries)
			index[key] = i
			entries = append(entries, Entry{
				SessionID: key[0], Provider: key[1], SourceEventKey: key[2], Payload: event.GetPayload(),
			})
		}
		for _, id := range event.GetSubscriptionIds() {
			if !slices.Contains(entries[i].SubscriptionIDs, id) {
				entries[i].SubscriptionIDs = append(entries[i].SubscriptionIDs, id)
			}
		}
	}
	return entries
}
