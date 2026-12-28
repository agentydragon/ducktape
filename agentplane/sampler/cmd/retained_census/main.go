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
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/sampler/cmd/retained_census/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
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

// validExecutorLegacy accepts an exact Environment or the complete
// historical encoding. The census classifies retained rows, so it must
// recognize legacy shapes instead of reporting them all invalid.
func validExecutorLegacy(destination *identitypb.SandboxDestination) bool {
	target, owner := destination.GetTarget(), destination.GetOwner()
	if target.GetUid() == "" {
		return false
	}
	if target.GetNamespace() == "" {
		return owner == nil
	}
	return target.GetName() != "" && owner.GetNamespace() == target.GetNamespace() && owner.GetName() == target.GetName()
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
		expected = dest.GetTarget().GetUid()
		switch {
		case !validExecutorLegacy(dest) || !canonicaluuid.Valid(expected):
			executor = "invalid_executor/"
		case dest.GetOwner() != nil:
			executor = "namespace_owner/"
		case dest.GetTarget().GetName() != "":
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
	// TargetUID decodes reserved field 1 and rejects mixed or malformed targets.
	uid := sessionplacement.TargetUID(p)
	if !canonicaluuid.Valid(uid) {
		return executor + "invalid_placement"
	}
	kind, field := "central/", p.GetCentralSamplerV1().GetExecutorEnvironmentUid()
	if host := p.GetEnvironmentHosted(); host != nil {
		kind, field = "hosted/", host.GetEnvironmentUid()
	}
	shape := "uid"
	if field == "" {
		shape = "nested"
	}
	if (expected != "" && uid != expected) || (source == "configuration" && p.GetCentralSamplerV1() == nil) {
		shape += "/mismatch"
	}
	return executor + kind + shape
}
