package journalmaintenance

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestHealthWithoutReplicationOrArchiving(t *testing.T) {
	ctx := t.Context()
	fixture, err := postgres.Start(ctx, postgres.NoMigrations)
	if err != nil {
		t.Fatal(err)
	}
	defer fixture.Close()
	db, err := sql.Open("postgres", fixture.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err := db.ExecContext(ctx, `CREATE ROLE http_body_monitor LOGIN PASSWORD 'test' IN ROLE pg_monitor`); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(fixture.URL)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword("http_body_monitor", "test")
	monitor, err := monitorDB(u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer monitor.Close()
	var readOnly string
	if err := monitor.QueryRowContext(ctx, "SHOW transaction_read_only").Scan(&readOnly); err != nil || readOnly != "on" {
		t.Fatalf("read-only monitor = %q, %v", readOnly, err)
	}
	client := &http.Client{}
	for _, tc := range []struct {
		status int
		age    time.Duration
	}{
		{http.StatusServiceUnavailable, 0}, {http.StatusOK, 61 * time.Second}, {http.StatusOK, -time.Minute},
	} {
		client.Transport = mimirResponse(t, tc.status, time.Now().Add(-tc.age))
		if _, err := measure(ctx, client, monitor, time.Minute); err == nil {
			t.Fatalf("accepted unavailable or invalid metrics: %+v", tc)
		}
	}
	client.Transport = mimirResponse(t, http.StatusOK, time.Now().Add(-65*time.Second))
	raw, err := measure(ctx, client, monitor, 75*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var s sample
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if s.Primary == "" || s.UpdatedAt.IsZero() || s.Free == nil || *s.Free != 50<<30 || s.ArchiveFree == nil || *s.ArchiveFree != 9<<30 ||
		s.Pending == nil || *s.Pending != 0 || s.SlotsOK || s.ArchiveOK || s.Lag != nil || s.Retained != nil {
		t.Fatalf("unexpected guard sample: %s", raw)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func mimirResponse(t *testing.T, status int, at time.Time) roundTrip {
	t.Helper()
	var rows []any
	for _, disk := range disks {
		free := int64(50 << 30)
		if disk.archive {
			free = 9 << 30
		}
		for _, name := range disk.instances {
			for key, value := range map[string]int64{"bytes": free, "observed": at.Unix()} {
				rows = append(rows, map[string]any{"metric": map[string]string{disk.label: name, "reading": key}, "value": []any{at.Unix(), strconv.FormatInt(value, 10)}})
			}
		}
	}
	data, err := json.Marshal(map[string]any{"status": "success", "data": map[string]any{"resultType": "vector", "result": rows}})
	if err != nil {
		t.Fatal(err)
	}
	return func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Host != "mimir-gateway.monitoring.svc.cluster.local" ||
			req.URL.Path != "/prometheus/api/v1/query" || req.URL.Query().Get("query") != DiskQuery() || req.Header.Get("Authorization") != "" {
			t.Fatal("unexpected monitoring request")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	}
}
