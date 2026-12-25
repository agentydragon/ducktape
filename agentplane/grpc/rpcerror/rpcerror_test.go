package rpcerror

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type recorder struct{ records []slog.Record }

func (*recorder) Enabled(context.Context, slog.Level) bool { return true }
func (r *recorder) Handle(_ context.Context, record slog.Record) error {
	r.records = append(r.records, record)
	return nil
}
func (r *recorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *recorder) WithGroup(string) slog.Handler      { return r }

func TestFail(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	cause := errors.New("test-only upstream failure")
	for _, test := range []struct {
		name  string
		ctx   context.Context
		code  codes.Code
		level *slog.Level
	}{
		{"unavailable logs a warning", t.Context(), codes.Unavailable, new(slog.LevelWarn)},
		{"internal logs an error", t.Context(), codes.Internal, new(slog.LevelError)},
		{"ended call logs nothing", canceled, codes.Unavailable, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			logs := &recorder{}
			previous := slog.Default()
			slog.SetDefault(slog.New(logs))
			t.Cleanup(func() { slog.SetDefault(previous) })

			err := Fail(test.ctx, test.code, "test operation failed", cause)

			if got := status.Convert(err); got.Code() != test.code || !strings.Contains(got.Message(), cause.Error()) {
				t.Fatalf("Fail returned %v, want code %v carrying the cause", err, test.code)
			}
			if test.level == nil {
				if len(logs.records) != 0 {
					t.Fatalf("logged %d records after the call ended", len(logs.records))
				}
				return
			}
			if len(logs.records) != 1 || logs.records[0].Level != *test.level {
				t.Fatalf("records = %v, want one at %v", logs.records, *test.level)
			}
			var logged any
			logs.records[0].Attrs(func(attr slog.Attr) bool {
				if attr.Key == "error" {
					logged = attr.Value.Any()
				}
				return true
			})
			if logged != cause {
				t.Fatalf("logged error = %v, want the cause", logged)
			}
		})
	}
}
