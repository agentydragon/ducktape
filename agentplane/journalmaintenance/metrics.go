package journalmaintenance

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// The WAL directory shares the data PVC on both staging instances. Review the
// inventory again after a storage move. A disappeared series must stop writes.
type disk struct {
	selector, label string
	archive         bool
	instances       []string
}

var disks = []disk{
	{
		`kubelet_volume_stats_available_bytes{namespace="agentplane-staging",persistentvolumeclaim=~"postgres-.+"}`, "persistentvolumeclaim", false,
		[]string{"postgres-1", "postgres-3"},
	},
	{
		`linstor_storage_pool_capacity_free_bytes{storage_pool="ssd",node=~"ovh-ns104952|ovh-ns1001419"}`, "node", false,
		[]string{"ovh-ns104952", "ovh-ns1001419"},
	},
	{
		`SeaweedFS_volumeServer_resource{namespace="seaweedfs",pod=~".*volume-hdd-.*",type="avail"}`, "pod", true,
		[]string{"seaweedfs-volume-hdd-piraeus-102453-0", "seaweedfs-volume-hdd-piraeus-103656-0", "seaweedfs-volume-hdd-piraeus-103711-0"},
	},
	{
		`linstor_storage_pool_capacity_free_bytes{storage_pool="hdd",node=~"ovh-ns102453|ovh-ns103656|ovh-ns103711"}`, "node", true,
		[]string{"ovh-ns102453", "ovh-ns103656", "ovh-ns103711"},
	},
}

// Fetch bytes and the *scrape* times in one instant query. The outer Prometheus
// result timestamp is the evaluation time, even for cached samples.
func DiskQuery() string {
	var terms []string
	for _, d := range disks {
		for _, reading := range []string{"bytes", "observed"} {
			expr := d.selector
			if reading == "observed" {
				expr = "timestamp(" + expr + ")"
			}
			terms = append(terms, fmt.Sprintf(`label_replace(min by (%s) (%s), "reading", "%s", "%s", ".+")`, d.label, expr, reading, d.label))
		}
	}
	return strings.Join(terms, " or ")
}

// Capacity gives the minimum free space and the oldest scrape in a single round.
type Capacity struct {
	Observed          time.Time
	Free, ArchiveFree int64
}

// DiskCapacity requires one value and source timestamp for every expected disk.
func DiskCapacity(raw []byte, started, now time.Time) (Capacity, error) {
	var response struct {
		Status   string
		Warnings []string
		Data     struct {
			ResultType string
			Result     []struct {
				Metric map[string]string
				Value  []json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return Capacity{}, err
	}
	if response.Status != "success" || len(response.Warnings) != 0 || response.Data.ResultType != "vector" {
		return Capacity{}, errors.New("incomplete Mimir query")
	}
	c := Capacity{Observed: started, Free: math.MaxInt64, ArchiveFree: math.MaxInt64}
	expected := make(map[string]*int64)
	for _, d := range disks {
		dest := &c.Free
		if d.archive {
			dest = &c.ArchiveFree
		}
		for _, name := range d.instances {
			key := d.label + "=" + name
			expected[key+"/bytes"] = dest
			expected[key+"/observed"] = nil
		}
	}
	for _, row := range response.Data.Result {
		reading := row.Metric["reading"]
		delete(row.Metric, "reading")
		if len(row.Metric) != 1 || len(row.Value) != 2 {
			return Capacity{}, errors.New("unexpected disk series")
		}
		var key string
		for label, name := range row.Metric {
			key = label + "=" + name + "/" + reading
		}
		dest, ok := expected[key]
		var text string
		if !ok || json.Unmarshal(row.Value[1], &text) != nil {
			return Capacity{}, fmt.Errorf("unexpected, duplicate or malformed disk reading %q", key)
		}
		delete(expected, key)
		n, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(n) || n < 0 || n >= math.MaxInt64 {
			return Capacity{}, fmt.Errorf("invalid disk reading %q", key)
		}
		if reading == "bytes" {
			*dest = min(*dest, int64(n))
		} else {
			seconds, fraction := math.Modf(n)
			at := time.Unix(int64(seconds), int64(fraction*1e9)).UTC()
			if n == 0 || at.After(now) {
				return Capacity{}, fmt.Errorf("invalid scrape time for %q", key)
			}
			if at.Before(c.Observed) {
				c.Observed = at
			}
		}
	}
	for key := range expected {
		return Capacity{}, fmt.Errorf("missing disk reading %q", key)
	}
	return c, nil
}
