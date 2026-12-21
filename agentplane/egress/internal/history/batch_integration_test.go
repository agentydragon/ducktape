package history

import (
	"reflect"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
)

func TestBatchPreservesNullableFields(t *testing.T) {
	store := testStore(t, 10)
	subject := uniqueSubject()
	at := time.Now()
	full := fullyPopulated(subject, at)
	blank := stored(subject, at.Add(time.Second))
	blank.Rule, blank.Binding = new(int), new(string)
	want := []decision.Record{full, blank, stored(subject, at.Add(2*time.Second))}
	if err := store.Append(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	got, err := store.Recent(t.Context(), subject)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got, want)
	for i := range got {
		got[i].At = got[i].At.UTC()
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Fatalf("record %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}
