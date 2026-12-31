package codestore

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func BenchmarkCodeModeDatabaseCall(b *testing.B) {
	dsn := database.Clone(b)
	supervisorDB, samplerDB := postgres.Open(b, dsn), postgres.Open(b, dsn)
	const session = "fixture-round-trip"
	seedSession(b, supervisorDB, session, "fixture-cell")
	ctx, cancel := context.WithTimeout(b.Context(), time.Minute)
	defer cancel()
	store := New(supervisorDB)
	cell, err := store.Claim(ctx, uuid.New(), 1, 1, time.Minute)
	if err != nil || cell == nil {
		b.Fatalf("claim = %+v, %v", cell, err)
	}
	listener, err := wakeups.Listen(ctx, dsn, "code_mode_cell_activity", "code_mode_cell_input")
	if err != nil {
		b.Fatal(err)
	}
	defer listener.Close()
	activity, end, err := listener.SubscribeKey("code_mode_cell_activity", session)
	if err != nil {
		b.Fatal(err)
	}
	defer end()
	input, endInput, err := listener.SubscribeKey("code_mode_cell_input", cell.InputKey)
	if err != nil {
		b.Fatal(err)
	}
	defer endInput()
	call := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Call{Call: &codemodepb.Call{
		Request: &codemodepb.Call_InvokeTool{InvokeTool: &codemodepb.InvokeTool{
			Name: "fixture_tool", ArgumentsJson: []byte(`{"input":"fixture"}`),
		}},
	}}}
	answer, err := proto.Marshal(&codemodepb.CallResult{Result: &codemodepb.CallResult_ToolResultJson{
		ToolResultJson: []byte(`{"result":"fixture"}`),
	}})
	if err != nil {
		b.Fatal(err)
	}
	var elapsed []time.Duration
	await := func(wake <-chan struct{}) {
		b.Helper()
		select {
		case <-wake:
		case <-ctx.Done():
			b.Fatal(ctx.Err())
		}
	}
	for b.Loop() {
		started := time.Now()
		seq, err := store.Append(ctx, cell, []*codemodepb.CellEvent{call}, 1024)
		if err != nil || len(seq) != 1 {
			b.Fatalf("append: %v, %v", seq, err)
		}
		await(activity)
		var kind string
		if err := samplerDB.QueryRowContext(ctx, `SELECT kind FROM code_mode_cell_event
			WHERE session_id=$1 AND cell_id=$2 AND seq=$3`, cell.SessionID, cell.ID, seq[0]).Scan(&kind); err != nil {
			b.Fatal(err)
		}
		if kind != "call" {
			b.Fatalf("received event kind %q", kind)
		}
		if _, err := samplerDB.ExecContext(ctx, `INSERT INTO code_mode_call_result(session_id,cell_id,seq,result_proto)
			VALUES ($1,$2,$3,$4)`, cell.SessionID, cell.ID, seq[0], answer); err != nil {
			b.Fatal(err)
		}
		await(input)
		result, err := store.ReadCallResult(ctx, cell, seq[0])
		if err != nil || result == nil {
			b.Fatalf("result = %+v, %v", result, err)
		}
		elapsed = append(elapsed, time.Since(started))
	}
	reportCodeModeLatency(b, elapsed)
}

func BenchmarkCodeModeOutputCommit(b *testing.B) {
	for _, batchSize := range []int{1, 4, 16} {
		b.Run(fmt.Sprintf("batch%d", batchSize), func(b *testing.B) {
			dsn := database.Clone(b)
			db := postgres.Open(b, dsn)
			seedSession(b, db, "fixture-output-session", "fixture-output-cell")
			ctx, cancel := context.WithTimeout(b.Context(), time.Minute)
			defer cancel()
			store := New(db)
			cell, err := store.Claim(ctx, uuid.New(), 1, 1, time.Minute)
			if err != nil || cell == nil {
				b.Fatalf("claim = %+v, %v", cell, err)
			}
			cell.Start.Limits.UnreadOutputBytes = 1 << 30
			events := make([]*codemodepb.CellEvent, batchSize)
			for i := range events {
				events[i] = &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Output{Output: &codemodepb.Output{
					Content: &codemodepb.Output_Data{Data: make([]byte, 1024)}, Kind: codemodepb.Output_KIND_TEXT,
				}}}
			}
			b.SetBytes(int64(batchSize) * 1024)
			var elapsed []time.Duration
			for b.Loop() {
				started := time.Now()
				if _, err := store.Append(ctx, cell, events, 2048); err != nil {
					b.Fatal(err)
				}
				elapsed = append(elapsed, time.Since(started))
			}
			reportCodeModeLatency(b, elapsed)
		})
	}
}

func reportCodeModeLatency(b *testing.B, samples []time.Duration) {
	if len(samples) == 0 {
		return
	}
	slices.Sort(samples)
	for _, p := range []int{50, 95, 99} {
		i := ((p*len(samples) + 99) / 100) - 1
		b.ReportMetric(float64(samples[i].Microseconds())/1000, fmt.Sprintf("p%d-ms", p))
	}
}
