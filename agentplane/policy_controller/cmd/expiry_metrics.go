package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/prometheus/client_golang/prometheus"
)

var bindingExpiryOverdue = prometheus.NewDesc(
	"agentplane_policy_binding_expiry_overdue_seconds",
	"Seconds since the oldest deadline among PolicyBindings still in PostgreSQL, or zero if none are overdue.",
	nil, nil,
)

type bindingExpiryCollector struct {
	store *identitystore.Store
}

func (bindingExpiryCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- bindingExpiryOverdue
}

func (c bindingExpiryCollector) Collect(ch chan<- prometheus.Metric) {
	// Keep the database read below the metrics scrape deadline.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	seconds, err := c.store.PolicyBindingExpiryOverdue(ctx)
	if err != nil {
		slog.WarnContext(ctx, "reading PolicyBinding expiry for metrics", "error", err)
		return
	}
	ch <- prometheus.MustNewConstMetric(bindingExpiryOverdue, prometheus.GaugeValue, seconds)
}
