package providerrequest

import (
	"bytes"
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

func TestNativeContextContract(t *testing.T) {
	for api, native := range natives {
		t.Run(string(api), func(t *testing.T) {
			state := native.NewContext()
			if err := state.SetRecordOffset(-1); !errors.Is(err, protocol.ErrInvalid) {
				t.Fatalf("negative offset: %v", err)
			}
			if err := state.SetRecordOffset(23); err != nil {
				t.Fatal(err)
			}
			origin := protocol.RecordOrigin{Kind: protocol.RecordOriginUserInput, SourceID: "input"}
			if err := state.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "hello"}}, origin); err != nil {
				t.Fatal(err)
			}
			if err := state.SetRecordOffset(3); !errors.Is(err, protocol.ErrInvalid) {
				t.Fatalf("offset after append: %v", err)
			}
			clone := state.Clone()
			update := protocol.RecordOrigin{Kind: protocol.RecordOriginCompaction, SourceID: "replacement"}
			if err := clone.AddEnvironment([]protocol.ContentPart{{Type: "input_text", Text: "new environment"}}, true, update); err != nil {
				t.Fatal(err)
			}
			if state.RecordCount() != 1 || state.OriginAt(0) != origin {
				t.Fatal("updating clone changed the original context")
			}
			// Providers may prepend or append the environment to a replacement.
			first, second := clone.OriginAt(0), clone.OriginAt(1)
			if clone.RecordCount() != 2 || !(first == origin && second == update || first == update && second == origin) {
				t.Fatalf("origins after replacement: %+v, %+v", first, second)
			}
			records, err := clone.Records()
			if err != nil {
				t.Fatal(err)
			}
			restored := native.NewContext()
			for i, record := range records {
				if err := restored.AppendContextRecords([]protocol.ContextRecord{{Native: record, Origin: clone.OriginAt(i)}}); err != nil {
					t.Fatal(err)
				}
			}
			got, err := restored.Records()
			if err != nil || len(got) != 2 {
				t.Fatalf("restored %d records: %v", len(got), err)
			}
			for i, record := range got {
				if !bytes.Equal(record, records[i]) || restored.OriginAt(i) != clone.OriginAt(i) {
					t.Fatalf("record %d changed during reload", i)
				}
			}
		})
	}
}
