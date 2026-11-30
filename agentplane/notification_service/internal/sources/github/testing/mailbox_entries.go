package testing

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	mailboxtesting "github.com/agentydragon/ducktape/agentplane/notification_service/internal/mailbox/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model"
	"github.com/google/uuid"
)

// Entry is one event appended to a Session's mailbox.
type Entry struct {
	Cursor int64
	Event  sourceadapter.EventIdentity
	// Payload is the provider's JSON object for the event.
	Payload json.RawMessage
	// SubscriptionIDs are the subscriptions the event matched, in ID order.
	SubscriptionIDs []uuid.UUID
}

// Page is the events appended for a Session.
type Page struct{ Entries []Entry }

// MailboxEntries are the events appended for a Session, each with a cursor in append order. The identity of an
// observation, mergeability or snapshot event is decoded from its source event key; a webhook delivery has none.
func MailboxEntries(fake *mailboxtesting.Fake, sessionID string) []Entry {
	var entries []Entry
	for _, stored := range fake.Entries() {
		if stored.SessionID != sessionID {
			continue
		}
		var ids []uuid.UUID
		for _, id := range stored.SubscriptionIDs {
			ids = append(ids, uuid.MustParse(id))
		}
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		entries = append(entries, Entry{
			Cursor: int64(len(entries)) + 1, Event: eventIdentity(stored.SourceEventKey),
			Payload: stored.Payload, SubscriptionIDs: ids,
		})
	}
	return entries
}

func eventIdentity(key string) sourceadapter.EventIdentity {
	parts := strings.Split(key, ":")
	number := func(i int) int64 {
		value, err := strconv.ParseInt(parts[i], 10, 64)
		if err != nil {
			panic(fmt.Sprintf("source event key %q: %v", key, err))
		}
		return value
	}
	switch parts[0] {
	case "observation":
		return sourceadapter.WrapGitHubObservationEvent(githubmodel.ObservationEvent{
			AppID: number(1), RepositoryID: number(2), Event: githubmodel.EventName(parts[3]), Sequence: number(4),
		})
	case "mergeability":
		return sourceadapter.WrapGitHubMergeabilityEvent(githubmodel.MergeabilityEvent{
			AppID: number(1), RepositoryID: number(2), PullRequestNumber: number(3), Sequence: number(4),
		})
	case "mergeability_snapshot":
		return sourceadapter.WrapGitHubMergeabilitySnapshotEvent(githubmodel.MergeabilitySnapshotEvent{
			AppID: number(1), RepositoryID: number(2), PullRequestNumber: number(3), Version: number(4),
		})
	default:
		return nil
	}
}
