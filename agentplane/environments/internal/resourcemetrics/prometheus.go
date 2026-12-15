// Package resourcemetrics reads current Sandbox measurements from a Prometheus-compatible query API.
package resourcemetrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	URL                   string `mapstructure:"url"`
	RequestTimeoutSeconds int    `mapstructure:"request_timeout_seconds"`
	MaxSampleAgeSeconds   int    `mapstructure:"max_sample_age_seconds"`
}

func (c Config) Validate() error {
	u, err := url.Parse(c.URL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("url must be an absolute HTTP(S) Prometheus base URL without credentials, query or fragment")
	}
	if c.RequestTimeoutSeconds < 1 || c.RequestTimeoutSeconds > 30 ||
		c.MaxSampleAgeSeconds < 1 || c.MaxSampleAgeSeconds > 300 {
		return errors.New("request_timeout_seconds must be 1..30 and max_sample_age_seconds must be 1..300")
	}
	return nil
}

type Client struct {
	queryURL string
	client   *http.Client
	maxAge   time.Duration
}

func New(c Config) *Client {
	return &Client{
		queryURL: strings.TrimRight(c.URL, "/") + "/api/v1/query",
		maxAge:   time.Duration(c.MaxSampleAgeSeconds) * time.Second,
		client: &http.Client{
			Timeout:       time.Duration(c.RequestTimeoutSeconds) * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

type Sample struct {
	At    time.Time
	Value int64
}

type Series struct {
	Labels map[string]string
	Latest Sample
}

const (
	MemoryWorkingSet = "container_memory_working_set_bytes"
	VolumeCapacity   = "kubelet_volume_stats_capacity_bytes"
	VolumeAvailable  = "kubelet_volume_stats_available_bytes"
	VolumeInodesFree = "kubelet_volume_stats_inodes_free"
	VolumeInodes     = "kubelet_volume_stats_inodes"
)

// Current uses an instant query with a short range selector to preserve the original scrape time.
// Instant vector timestamps would instead report the evaluation time, making old data look fresh.
func (c *Client) Current(ctx context.Context, namespace string) ([]Series, error) {
	names := strings.Join([]string{MemoryWorkingSet, VolumeCapacity, VolumeAvailable, VolumeInodesFree, VolumeInodes}, "|")
	query := fmt.Sprintf(`{__name__=~%q,namespace=%q}[%ds]`, names, namespace, int(c.maxAge.Seconds()))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.queryURL+"?"+url.Values{"query": {query}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Prometheus query returned HTTP %d", resp.StatusCode)
	}
	const maxResponseBytes = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxResponseBytes {
		return nil, errors.New("Prometheus response exceeds the resource query limit")
	}
	var result struct {
		Status string
		Data   struct {
			ResultType string
			Result     []struct {
				Metric map[string]string
				Values [][]json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	if result.Status != "success" || result.Data.ResultType != "matrix" {
		return nil, errors.New("Prometheus resource query did not return a successful matrix")
	}
	now := time.Now()
	series := make([]Series, 0, len(result.Data.Result))
	for _, item := range result.Data.Result {
		if item.Metric["namespace"] != namespace || len(item.Values) == 0 {
			continue
		}
		point := item.Values[len(item.Values)-1]
		var seconds float64
		var raw string
		if len(point) != 2 || json.Unmarshal(point[0], &seconds) != nil || json.Unmarshal(point[1], &raw) != nil {
			continue
		}
		value, err := strconv.ParseFloat(raw, 64)
		at := time.UnixMilli(int64(seconds * 1000))
		if err != nil || math.IsNaN(value) || value < 0 || value >= math.Exp2(63) ||
			at.Before(now.Add(-c.maxAge)) || at.After(now.Add(5*time.Second)) {
			continue
		}
		series = append(series, Series{Labels: item.Metric, Latest: Sample{At: at, Value: int64(value)}})
	}
	return series, nil
}
