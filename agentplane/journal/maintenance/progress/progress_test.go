package progress

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"
)

func TestJournalProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
		defer slog.SetDefault(previous)
		scan := Start(t.Context(), "central-sampler", true, 100)
		scan.Advance(24, 1000, 250)
		scan.FinishSession(SessionScanned)
		time.Sleep(scanProgressInterval)
		synctest.Wait()
		scan.Close(t.Context())

		decoder := json.NewDecoder(&logs)
		var start, progress, end map[string]any
		for _, row := range []*map[string]any{&start, &progress, &end} {
			if err := decoder.Decode(row); err != nil {
				t.Fatal(err)
			}
		}
		if start["scan_units_done"] != float64(0) || progress["estimated_remaining_seconds"] != float64(90) ||
			end["scan_ended"] != true || end["scan_units_done"] != float64(25) ||
			end["sessions_scanned"] != float64(1) || end["removed_encoded_bytes"] != float64(250) ||
			end["estimated_remaining_seconds"] != nil {
			t.Fatalf("unexpected scan progress %v %v %v", start, progress, end)
		}
	})
}
