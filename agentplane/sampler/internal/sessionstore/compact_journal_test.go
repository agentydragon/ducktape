package sessionstore

import (
	"slices"
	"testing"
)

func TestListJournalSessionsUsesExclusiveKeyset(t *testing.T) {
	store := newTestStore(t)
	want := []string{openSessionForStore(t, store, "").ID, openSessionForStore(t, store, "").ID}
	slices.Sort(want)
	var actual []string
	for after := ""; ; {
		page, err := store.ListJournalSessions(t.Context(), after, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		if len(actual) == len(want) || len(page) != 1 {
			t.Fatalf("unexpected page %v after %q", page, after)
		}
		actual = append(actual, page[0])
		after = page[0]
	}
	if !slices.Equal(actual, want) {
		t.Fatalf("listed %v, want %v", actual, want)
	}
}
