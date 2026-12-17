package journalmaintenance

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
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
	if len(rows) != 20 || strings.Count(DiskQuery(), "timestamp(") != 4 {
		t.Fatal("review disk inventory")
	}
	rows[19].Value[1] = "942.5"
	got, err := DiskCapacity(vector(t, rows), now, now)
	if err != nil || got.Free != 45<<30 || got.ArchiveFree != 12<<30 || !got.Observed.Equal(now.Add(-57500*time.Millisecond)) {
		t.Fatalf("capacity = %+v, %v", got, err)
	}
	for i := range rows {
		if _, err := DiskCapacity(vector(t, slices.Delete(slices.Clone(rows), i, i+1)), now, now); err == nil {
			t.Errorf("accepted missing %v", rows[i].Metric)
		}
	}
	for _, bad := range [][]metric{append(slices.Clone(rows), rows[0]), nil} {
		if _, err := DiskCapacity(vector(t, bad), now, now); err == nil {
			t.Error("accepted duplicate or empty series")
		}
	}
	for _, bad := range []any{"NaN", "+Inf", "-1", 123.0, nil} {
		rows[0].Value[1] = bad
		if _, err := DiskCapacity(vector(t, rows), now, now); err == nil {
			t.Errorf("accepted bytes %v", bad)
		}
	}
	rows = diskReadings(now)
	rows[19].Value[1] = "1000.1"
	if _, err := DiskCapacity(vector(t, rows), now, now); err == nil {
		t.Error("accepted future scrape")
	}
}
