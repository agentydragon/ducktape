// Command retained_census counts stored address shapes before retiring their readers.
// Only aggregate counts leave the process. Never log a DSN, a payload or a decode error.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/cmd/retained_census/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func main() {
	url := os.Getenv("DATABASE_URL")
	if len(os.Args) != 2 || url == "" {
		fmt.Fprintln(os.Stderr, "set DATABASE_URL and run retained_census session_dispatcher|central_sampler|sandbox_service")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db, err := postgres.Open(ctx, url, 1, 1)
	if err != nil {
		fmt.Fprintln(os.Stderr, "database connection failed")
		os.Exit(1)
	}
	defer db.Close()
	counts, err := census(ctx, db, os.Args[1])
	if err != nil || json.NewEncoder(os.Stdout).Encode(counts) != nil {
		fmt.Fprintln(os.Stderr, "incomplete census, discard the result")
		os.Exit(1)
	}
}

func scan[T any](ctx context.Context, page func(context.Context, *string) ([]T, error), visit func(T) string) error {
	var after *string
	for {
		rows, err := page(ctx, after)
		if err != nil || len(rows) == 0 {
			return err
		}
		for _, r := range rows {
			key := visit(r)
			after = &key
		}
	}
}

func census(ctx context.Context, db *sql.DB, mode string) (map[string]int, error) {
	counts := map[string]int{"rows": 0}
	add := func(source, state, uid string, data []byte) {
		counts["rows"]++
		counts[source+"/"+state+"/"+classify(source, uid, data)]++
	}
	err := postgres.Transaction(ctx, db, sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		q := sqlcdb.New(tx)
		switch mode {
		case "session_dispatcher":
			return scan(ctx, q.Sessions, func(r sqlcdb.SessionsRow) string {
				state := "open"
				if r.Closed {
					state = "closed"
				}
				add("spec", state, r.UID, r.Spec)
				// A handoff can leave the original receipt pointing at a different UID.
				if r.CreationSpec != nil {
					add("creation_spec", state, "", r.CreationSpec)
				}
				return r.SessionID
			})
		case "central_sampler":
			return scan(ctx, q.Configurations, func(r sqlcdb.ConfigurationsRow) string {
				state := "not_stopped"
				if r.Missing {
					state = "missing_conversation"
				} else if r.Stopped {
					state = "stopped"
				}
				add("configuration", state, "", r.Configuration)
				return r.ID
			})
		case "sandbox_service":
			if err := scan(ctx, q.Feeds, func(r sqlcdb.FeedsRow) string {
				if !canonicaluuid.Valid(r.UID) {
					counts["feed/all/uid_gap"]++
				}
				add("feed", "all", r.UID, r.FeedState)
				return r.Key
			}); err != nil {
				return err
			}
			return scan(ctx, q.Summaries, func(r sqlcdb.SummariesRow) string {
				add("summary", "all", "", r.Attached)
				return r.Key
			})
		default:
			return errors.New("unknown database")
		}
	})
	if err != nil {
		return nil, err
	}
	return counts, nil
}

func classify(source, expected string, data []byte) string {
	if data == nil {
		return "absent"
	}
	var p *sessionpb.SessionPlacement
	var executor string
	switch source {
	case "configuration":
		var c sessionconfig.Configuration
		if proto.Unmarshal(data, &c) != nil {
			return "decode_error"
		}
		p = c.GetSpec().GetPlacement()
		dest := c.GetExecutor()
		target, owner := dest.GetTarget(), dest.GetOwner()
		expected = target.GetUid()
		// Only the census distinguishes historical addresses for operators.
		switch {
		case !canonicaluuid.Valid(expected):
			executor = "invalid_executor/"
		case target.GetNamespace() != "" && target.GetName() != "" &&
			owner.GetNamespace() == target.GetNamespace() && owner.GetName() == target.GetName():
			executor = "namespace_owner/"
		case owner != nil || target.GetNamespace() != "":
			executor = "invalid_executor/"
		case target.GetName() != "":
			executor = "named_executor/"
		default:
			executor = "uid_executor/"
		}
	case "feed":
		var feed historypb.SessionFeedState
		if proto.Unmarshal(data, &feed) != nil {
			return "decode_error"
		}
		p = feed.GetAttached().GetSpec().GetPlacement()
	case "summary":
		var attached sessionpb.Attached
		if proto.Unmarshal(data, &attached) != nil {
			return "decode_error"
		}
		p = attached.GetSpec().GetPlacement()
	default:
		var spec sessionpb.SessionSpec
		if proto.Unmarshal(data, &spec) != nil {
			return "decode_error"
		}
		p = spec.GetPlacement()
	}
	if p == nil {
		return executor + "no_placement"
	}
	// Classify retired targets without making live Session readers accept them.
	central := p.GetCentralSamplerV1()
	kind, uid, wire := "central/", central.GetExecutorEnvironmentUid(), central.ProtoReflect().GetUnknown()
	if host := p.GetEnvironmentHosted(); host != nil {
		kind, uid, wire = "hosted/", host.GetEnvironmentUid(), host.ProtoReflect().GetUnknown()
	}
	shape := "uid"
	nested, ok := uniqueBytes(wire, 1)
	if !ok || (nested != nil && uid != "") {
		return executor + "invalid_placement"
	}
	if nested != nil {
		value, ok := uniqueBytes(nested, 2)
		if !ok {
			return executor + "invalid_placement"
		}
		uid, shape = string(value), "nested"
	}
	if !canonicaluuid.Valid(uid) {
		return executor + "invalid_placement"
	}
	if (expected != "" && uid != expected) || (source == "configuration" && p.GetCentralSamplerV1() == nil) {
		shape += "/mismatch"
	}
	return executor + kind + shape
}

func uniqueBytes(wire []byte, field protowire.Number) ([]byte, bool) {
	var found []byte
	for len(wire) > 0 {
		num, typ, n := protowire.ConsumeField(wire)
		if n < 0 {
			return nil, false
		}
		if num == field {
			if typ != protowire.BytesType || found != nil {
				return nil, false
			}
			_, _, tag := protowire.ConsumeTag(wire)
			value, size := protowire.ConsumeBytes(wire[tag:n])
			if size <= 0 || len(value) == 0 {
				return nil, false
			}
			found = value
		}
		wire = wire[n:]
	}
	return found, true
}
