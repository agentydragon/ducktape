package main

import (
	"log/slog"
	"time"

	espb "github.com/buildbuddy-io/buildbuddy/proto/execution_stats"
	repb "github.com/buildbuddy-io/buildbuddy/proto/remote_execution"
	"github.com/prometheus/client_golang/prometheus"
)

type state int

const (
	uncertain state = iota
	pending
	running
	completed
)

func (s state) String() string {
	return [...]string{"uncertain", "pending", "running", "completed"}[s]
}

func classify(e *espb.Execution) state {
	switch e.GetStage() {
	case repb.ExecutionStage_COMPLETED:
		return completed
	case repb.ExecutionStage_EXECUTING:
		return running
	case repb.ExecutionStage_QUEUED, repb.ExecutionStage_UNKNOWN:
		// BuildBuddy inserts UNKNOWN before scheduling. Even a minutes-long
		// wait can have this stage. A worker timestamp overrides that inference.
		if e.GetExecutedActionMetadata().GetWorkerStartTimestamp().GetSeconds() > 0 {
			return running
		}
		return pending
	default:
		return uncertain
	}
}

type observation struct {
	suite string
	state state
}

type execution struct {
	observation
	lastSeen     time.Time
	pendingSince time.Time
	audited      bool
	hasRun       bool
}

type observer struct {
	records                                   map[string]*execution
	started, continuousSince                  time.Time
	lastScan                                  time.Time
	active, success, complete, historySuccess prometheus.Gauge
	counts                                    map[state]*prometheus.GaugeVec
	oldest                                    *prometheus.GaugeVec
	outcomes, firstPending                    *prometheus.CounterVec
	wait                                      *prometheus.HistogramVec
}

func newObserver(reg prometheus.Registerer, now time.Time) *observer {
	gauge := func(name, help string) prometheus.Gauge {
		m := prometheus.NewGauge(prometheus.GaugeOpts{Name: "buildbuddy_observer_" + name, Help: help})
		reg.MustRegister(m)
		return m
	}
	bySuite := func(name, help string) *prometheus.GaugeVec {
		m := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "buildbuddy_observer_" + name, Help: help}, []string{"suite"})
		reg.MustRegister(m)
		return m
	}
	o := &observer{
		records:        make(map[string]*execution),
		started:        now,
		active:         gauge("active_invocations", "Distinct active Ducktape test invocations in the latest discovery."),
		success:        gauge("last_success_timestamp_seconds", "Unix time of the last complete live scan."),
		complete:       gauge("scan_complete", "Whether all live lookups succeeded in the latest scan."),
		historySuccess: gauge("last_history_success_timestamp_seconds", "Unix time of the last complete retrospective search."),
		counts: map[state]*prometheus.GaugeVec{
			uncertain: bySuite("uncertain_executions", "Executions missing from a subsequent scan or in an ambiguous stage."),
			pending:   bySuite("pending_executions", "Distinct executions inferred to be waiting from UNKNOWN or QUEUED."),
			running:   bySuite("running_executions", "Distinct executions reported executing."),
		},
		oldest: bySuite("oldest_pending_seconds", "Age since first observing the oldest execution still reported pending."),
		outcomes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "buildbuddy_observer_executions_total",
			Help: "Completed executions with at least 60 seconds from enqueue to worker start, by live detection outcome.",
		}, []string{"suite", "outcome"}),
		firstPending: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "buildbuddy_observer_first_pending_total",
			Help: "Completed executions first observed pending before, during or after their recorded queue interval.",
		}, []string{"suite", "timing"}),
		wait: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "buildbuddy_observer_queue_duration_seconds",
			Help:    "Time from enqueue to worker start for completed executions.",
			Buckets: []float64{1, 5, 15, 30, 60, 120, 240, 480, 900, 1800},
		}, []string{"suite"}),
	}
	reg.MustRegister(o.outcomes, o.firstPending, o.wait)
	for _, suite := range targets {
		for _, timing := range []string{"before_queue", "in_wait", "after_start"} {
			o.firstPending.WithLabelValues(suite, timing)
		}
		for _, outcome := range []string{"seen_pending", "missed_pending", "unknown"} {
			o.outcomes.WithLabelValues(suite, outcome)
		}
	}
	return o
}

// Commit only whole scans. The caller serializes commits with metric collection.
func (o *observer) commit(now time.Time, active int, rows map[string]observation, err error) {
	if err != nil {
		o.complete.Set(0)
		o.continuousSince = time.Time{}
		return
	}
	if o.continuousSince.IsZero() || now.Sub(o.lastScan) > 35*time.Second {
		o.continuousSince = now
	}
	o.lastScan = now
	o.active.Set(float64(active))
	o.complete.Set(1)
	o.success.Set(float64(now.Unix()))
	for id, row := range rows {
		r := o.records[id]
		if r == nil {
			r = &execution{}
			o.records[id] = r
		}
		if r.state == completed {
			continue
		}
		if row.state == running {
			r.hasRun = true
		}
		if r.hasRun && row.state == pending {
			row.state = uncertain
		}
		if row.state == pending && r.pendingSince.IsZero() {
			r.pendingSince = now
		}
		if r.observation != row {
			slog.Info("execution observed", "execution_id", id, "suite", row.suite, "stage", row.state)
		}
		r.observation = row
		r.lastSeen = now
	}
	for _, suite := range targets {
		var n [completed]float64
		var age float64
		for id, r := range o.records {
			if r.suite != suite {
				continue
			}
			if now.Sub(r.lastSeen) > historyWindow {
				delete(o.records, id)
				continue
			}
			if r.state == completed {
				continue
			}
			current := r.state
			if _, ok := rows[id]; !ok {
				// A missing link can reflect cancellation, a completed invocation,
				// or delayed indexing. Never keep counting it as queued.
				if now.Sub(r.lastSeen) > 75*time.Second {
					continue
				}
				current = uncertain
			}
			n[current]++
			if current == pending {
				age = max(age, now.Sub(r.pendingSince).Seconds())
			}
		}
		for state, m := range o.counts {
			m.WithLabelValues(suite).Set(n[state])
		}
		o.oldest.WithLabelValues(suite).Set(age)
	}
}

func (o *observer) audit(now time.Time, rows []*espb.Execution) {
	o.historySuccess.Set(float64(now.Unix()))
	for _, e := range rows {
		md := e.GetExecutedActionMetadata()
		queued := md.GetQueuedTimestamp().AsTime()
		start := md.GetWorkerStartTimestamp().AsTime()
		end := md.GetWorkerCompletedTimestamp().AsTime()
		if queued.Unix() <= 0 || start.Before(queued) || start.Before(o.started) || !end.After(start) {
			continue
		}
		id := e.GetExecutionId()
		suite := targets[e.GetTargetLabel()]
		r := o.records[id]
		if r == nil {
			r = &execution{observation: observation{suite: suite}}
			o.records[id] = r
		}
		if r.audited {
			continue
		}
		r.audited = true
		r.state = completed
		r.lastSeen = now
		wait := start.Sub(queued)
		o.wait.WithLabelValues(suite).Observe(wait.Seconds())
		// UNKNOWN can persist after dispatch. Audit even very short waits,
		// where one delayed stage update can explain the entire signal.
		inWait := !r.pendingSince.Before(queued) && r.pendingSince.Before(start)
		if !r.pendingSince.IsZero() {
			timing := "after_start"
			if inWait {
				timing = "in_wait"
			} else if r.pendingSince.Before(queued) {
				timing = "before_queue"
			}
			o.firstPending.WithLabelValues(suite, timing).Inc()
		}
		if wait < time.Minute {
			continue
		}
		outcome := "unknown"
		if inWait {
			outcome = "seen_pending"
		} else if !o.continuousSince.IsZero() && !queued.Before(o.continuousSince) && !start.After(o.lastScan) {
			outcome = "missed_pending"
		}
		o.outcomes.WithLabelValues(suite, outcome).Inc()
		slog.Info("long queue wait", "execution_id", id, "suite", suite, "wait", wait, "outcome", outcome)
	}
}
