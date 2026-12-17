package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/httpbody/maintenance"
)

type metric struct {
	Metric map[string]string `json:"metric"`
	Value  []any             `json:"value"`
}

func diskReadings(now time.Time) []metric {
	var rows []metric
	for label, names := range map[string][]string{
		"persistentvolumeclaim": {"postgres-1", "postgres-3"},
		"node":                  {"ovh-ns104952", "ovh-ns1001419", "ovh-ns102453", "ovh-ns103656", "ovh-ns103711"},
		"pod":                   {"seaweedfs-volume-hdd-piraeus-102453-0", "seaweedfs-volume-hdd-piraeus-103656-0", "seaweedfs-volume-hdd-piraeus-103711-0"},
	} {
		for _, name := range names {
			gib := int64(100)
			switch name {
			case "ovh-ns104952":
				gib = 45
			case "seaweedfs-volume-hdd-piraeus-103711-0":
				gib = 12
			}
			add := func(key string, value int64) {
				rows = append(rows, metric{map[string]string{label: name, "reading": key}, []any{now.Unix(), strconv.FormatInt(value, 10)}})
			}
			add("bytes", gib<<30)
			add("observed", now.Unix()-3)
		}
	}
	return rows
}

func vector(t *testing.T, rows []metric) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"status": "success", "data": map[string]any{"resultType": "vector", "result": rows}})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDiskCapacity(t *testing.T) {
	now := time.Unix(1000, 0)
	rows := diskReadings(now)
	if len(rows) != 20 || strings.Count(maintenance.DiskQuery(), "timestamp(") != 4 {
		t.Fatal("review disk inventory")
	}
	rows[19].Value[1] = "942.5"
	got, err := maintenance.DiskCapacity(vector(t, rows), now, now)
	if err != nil || got.Free != 45<<30 || got.ArchiveFree != 12<<30 || !got.Observed.Equal(now.Add(-57500*time.Millisecond)) {
		t.Fatalf("capacity = %+v, %v", got, err)
	}
	for i := range rows {
		if _, err := maintenance.DiskCapacity(vector(t, slices.Delete(slices.Clone(rows), i, i+1)), now, now); err == nil {
			t.Errorf("accepted missing %v", rows[i].Metric)
		}
	}
	for _, bad := range [][]metric{append(slices.Clone(rows), rows[0]), nil} {
		if _, err := maintenance.DiskCapacity(vector(t, bad), now, now); err == nil {
			t.Error("accepted duplicate or empty series")
		}
	}
	for _, bad := range []any{"NaN", "+Inf", "-1", 123.0, nil} {
		rows[0].Value[1] = bad
		if _, err := maintenance.DiskCapacity(vector(t, rows), now, now); err == nil {
			t.Errorf("accepted bytes %v", bad)
		}
	}
	rows = diskReadings(now)
	rows[19].Value[1] = "1000.1"
	if _, err := maintenance.DiskCapacity(vector(t, rows), now, now); err == nil {
		t.Error("accepted future scrape")
	}
}

func TestPublish(t *testing.T) {
	// Each script lists every permitted kubectl call, including revocation.
	// A new sample must replace unhealthy values as well as healthy ones.
	type step struct {
		command, output, input string
		fail, interrupt        bool
	}
	const (
		status    = "get pod http-body-prune-abcde -o "
		postgres  = "exec -i postgres-3 -c postgres -- env "
		control   = "exec -i http-body-prune-abcde -c control -- "
		unhealthy = `{"slots_ok":false,"archive_ok":true}`
	)
	running := step{command: status, output: "uid http-body-prune Running"}
	done := step{command: status, output: "uid http-body-prune Succeeded"}
	get := "get --raw " + mimir + url.QueryEscape(maintenance.DiskQuery())
	disks := step{command: get}
	sql := step{command: postgres, output: "start\n" + unhealthy}
	put := step{command: control + "sh -c " + install, input: unhealthy}
	revoke := step{command: control + "rm -f /control/health.json"}
	for _, tc := range []struct {
		name    string
		success bool
		steps   []step
	}{
		{"completed", true, []step{running, disks, sql, put, done}},
		{"scrape jitter", true, []step{running, {command: get, output: "jitter"}, sql, put, done}},
		{"stale then fresh", true, []step{running, {command: get, output: "stale"}, {command: put.command, input: `{"pause":true}`}, running, disks, sql, put, done}},
		{"missing series", false, []step{running, {command: get, output: "missing"}, revoke}},
		{"standby", false, []step{running, disks, {command: postgres, output: "standby\n" + unhealthy}, revoke}},
		{"restart", false, []step{running, disks, sql, put, running, disks, {command: postgres, output: "new\n" + unhealthy}, revoke}},
		{"broken SQL", false, []step{running, disks, {command: postgres, output: "start\n{"}, revoke}},
		{"Mimir unavailable", false, []step{running, {command: get, fail: true}, revoke}},
		{"install failure", false, []step{running, disks, sql, {command: put.command, input: put.input, fail: true}, revoke}},
		{"interrupt", false, []step{running, disks, sql, {command: put.command, input: put.input, interrupt: true}, revoke}},
		{"new Pod", false, []step{running, disks, sql, put, {command: status, output: "other http-body-prune Running"}}},
		{"wrong owner", false, []step{{command: status, output: "uid other Running"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				steps := tc.steps
				p := publisher{diskMaxAge: 75 * time.Second, pod: "http-body-prune-abcde", primary: "postgres-3"}
				p.kube = func(ctx context.Context, input []byte, args ...string) ([]byte, error) {
					command := strings.Join(args, " ")
					if ctx.Err() != nil || len(steps) == 0 || !strings.HasPrefix(command, steps[0].command) {
						t.Fatalf("unexpected kubectl %s (remaining %v)", command, steps)
					}
					call := steps[0]
					steps = steps[1:]
					if call.command == postgres {
						checkProbe(t, input, args)
					} else if string(input) != call.input {
						t.Fatalf("sent %q, want %q", input, call.input)
					}
					if call.fail {
						return nil, errors.New("unavailable")
					}
					if call.interrupt {
						cancel()
					}
					if call.command == get {
						rows := diskReadings(time.Now())
						switch call.output {
						case "jitter":
							rows[19].Value[1] = strconv.FormatInt(time.Now().Unix()-65, 10)
						case "stale":
							rows[19].Value[1] = strconv.FormatInt(time.Now().Unix()-76, 10)
						case "missing":
							rows = rows[1:]
						}
						return vector(t, rows), nil
					}
					return []byte(call.output), nil
				}
				err := p.watch(ctx)
				if (err == nil) != tc.success || len(steps) != 0 {
					t.Fatalf("watch returned %v, remaining steps %v", err, steps)
				}
			})
		})
	}
}

func checkProbe(t *testing.T, input []byte, args []string) {
	t.Helper()
	if !strings.Contains(string(input), "pg_is_in_recovery()") ||
		!strings.Contains(string(input), "pg_replication_slots") || !strings.Contains(string(input), "pg_stat_archiver") ||
		!strings.Contains(strings.Join(args, " "), "default_transaction_read_only=on") ||
		!slices.Contains(args, "observed_at="+time.Now().UTC().Format(time.RFC3339Nano)) ||
		!slices.Contains(args, "free_bytes=48318382080") || !slices.Contains(args, "archive_free_bytes=12884901888") {
		t.Fatalf("bad SQL invocation: %q\n%s", args, input)
	}
}
