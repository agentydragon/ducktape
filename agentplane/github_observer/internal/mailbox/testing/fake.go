// Package mailboxtesting provides a fake Session Dispatcher mailbox for tests of event sources.
package mailboxtesting

import (
	"context"
	"slices"
	"sync"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
)

// Fake records the events appended to Session mailboxes and refuses them when told to.
type Fake struct {
	mu       sync.Mutex
	appended []*dispatcherpb.AppendMailboxEventRequest
	err      error
	// sessions maps a Dispatcher watch to its destination Session, which only the Dispatcher knows.
	sessions map[string]string
	// AfterAppend, if set, runs after each accepted append, as if something the source depends on changed while it
	// was appending a page.
	AfterAppend func()
}

func (f *Fake) AppendObservation(ctx context.Context, r *dispatcherpb.DeliverProviderObservationRequest) error {
	_, err := f.AppendMailboxEvent(ctx, &dispatcherpb.AppendMailboxEventRequest{Event: &dispatcherpb.MailboxEvent{
		Provider: r.Provider, SourceEventKey: r.SourceEventKey, SubscriptionIds: r.SubscriptionIds, Payload: r.Payload,
	}})
	return err
}

func (f *Fake) AppendMailboxEvent(_ context.Context, in *dispatcherpb.AppendMailboxEventRequest, _ ...grpc.CallOption) (*dispatcherpb.AppendMailboxEventResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.appended = append(f.appended, in)
	if f.AfterAppend != nil {
		f.AfterAppend()
	}
	return &dispatcherpb.AppendMailboxEventResponse{}, nil
}

// Requests are the appends accepted so far, in order.
func (f *Fake) Requests() []*dispatcherpb.AppendMailboxEventRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*dispatcherpb.AppendMailboxEventRequest(nil), f.appended...)
}

// Fail makes every later append fail with err; nil makes them succeed again.
func (f *Fake) Fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// Route delivers what is appended for the subscription to the Session's mailbox, as the Dispatcher does for the
// watch it assigned. An unrouted subscription is its own mailbox.
func (f *Fake) Route(subscriptionID uuid.UUID, sessionID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessions == nil {
		f.sessions = map[string]string{}
	}
	f.sessions[subscriptionID.String()] = sessionID
}

func (f *Fake) session(subscriptionID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if session, ok := f.sessions[subscriptionID]; ok {
		return session
	}
	return subscriptionID
}

// Entry is what the Session Dispatcher stores for the appends of one event: the first payload, and every
// subscription that appended it.
type Entry struct {
	SessionID, Provider, SourceEventKey string
	SubscriptionIDs                     []string
	Payload                             []byte
}

// Entries are the appended events as the Dispatcher stores them: an append of a key already stored adds its
// subscriptions to the entry and stores nothing new. Each append names one subscription, as
// mailbox.Observations requires.
func (f *Fake) Entries() []Entry {
	var entries []Entry
	index := map[[3]string]int{}
	for _, request := range f.Requests() {
		event := request.GetEvent()
		key := [3]string{f.session(event.GetSubscriptionIds()[0]), event.GetProvider(), event.GetSourceEventKey()}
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
