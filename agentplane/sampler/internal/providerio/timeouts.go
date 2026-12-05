package providerio

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// WithProviderIdleTimeout bounds provider silence: how long the runtime waits for the next valid
// semantic event while it is reading the stream. The budget starts once the response head is durably
// recorded. Hooks.Recording stops the clock while evidence is being written, and Hooks.Progress
// starts a fresh window after a semantic event is recorded. Time spent in the store therefore never
// counts as silence: a slow write must not look like a silent provider, cancel a healthy stream or
// abort the write itself. Each write is bounded by the store's own operation timeout instead. The
// returned stop function cancels the context and stops the timer.
func WithProviderIdleTimeout(parent context.Context, timeout time.Duration) (context.Context, protocol.ProviderHooks, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	clock := &idleClock{timeout: timeout, cancel: cancel}
	hooks := protocol.ProviderHooks{
		ResponseHeadRecorded: clock.start,
		Progress: func() error {
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			clock.restart()
			return nil
		},
		Recording: clock.pause,
	}
	stop := func() {
		clock.stop()
		cancel(context.Canceled)
	}
	return ctx, hooks, stop
}

// IdleClockPausedSink pauses the semantic-idle clock in hooks for the length of every evidence write,
// including raw wire bytes and non-semantic events. It returns sink unchanged when either is absent.
func IdleClockPausedSink(sink protocol.EvidenceSink, hooks protocol.ProviderHooks) protocol.EvidenceSink {
	if sink == nil || hooks.Recording == nil {
		return sink
	}
	return idleClockPausedSink{sink: sink, recording: hooks.Recording}
}

type idleClockPausedSink struct {
	sink      protocol.EvidenceSink
	recording func() func()
}

func (s idleClockPausedSink) Record(ctx context.Context, evidence protocol.ProviderEvidence, semanticProgress bool, observations ...*eventpb.Event) error {
	defer s.recording()()
	return s.sink.Record(ctx, evidence, semanticProgress, observations...)
}

// idleClock is a timer that can be paused. While running, deadline is when silence expires; while
// paused (pauses > 0), remaining is the silence budget left when the pause began.
type idleClock struct {
	mu        sync.Mutex
	timeout   time.Duration
	cancel    context.CancelCauseFunc
	timer     *time.Timer
	started   bool
	stopped   bool
	pauses    int
	deadline  time.Time
	remaining time.Duration
}

func (c *idleClock) start() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started || c.stopped {
		return
	}
	c.started = true
	c.timer = time.AfterFunc(c.timeout, c.expire)
	c.timer.Stop()
	c.arm(c.timeout)
}

// restart gives the stream a fresh silence window after recorded semantic progress.
func (c *idleClock) restart() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started && !c.stopped {
		c.arm(c.timeout)
	}
}

// pause stops the clock until the returned function runs. Pauses may nest.
func (c *idleClock) pause() func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pauses++
	if c.pauses == 1 && c.started && !c.stopped {
		c.timer.Stop()
		c.remaining = time.Until(c.deadline)
	}
	return c.resume
}

func (c *idleClock) resume() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pauses--
	if c.pauses == 0 && c.started && !c.stopped {
		c.arm(c.remaining)
	}
}

// arm runs the clock for budget, or holds it as the remaining budget while paused. Callers hold mu.
func (c *idleClock) arm(budget time.Duration) {
	if c.pauses > 0 {
		c.remaining = budget
		return
	}
	c.deadline = time.Now().Add(budget)
	c.timer.Reset(max(budget, 0))
}

func (c *idleClock) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || c.pauses > 0 {
		return
	}
	// A timer that fired before a restart or resume re-armed it is stale.
	if remaining := time.Until(c.deadline); remaining > 0 {
		c.timer.Reset(remaining)
		return
	}
	c.stopped = true
	c.cancel(&protocol.ProviderPhaseTimeoutError{Phase: protocol.ProviderTimeoutSemanticIdle, Timeout: c.timeout, Cause: context.DeadlineExceeded})
}

func (c *idleClock) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = true
	if c.timer != nil {
		c.timer.Stop()
	}
}

// WithProviderResponseHeaderTimeout wraps a client with a per-request budget to obtain response
// headers, including request transmission. It preserves the underlying transport and any
// service-SVID TLS clone.
func WithProviderResponseHeaderTimeout(client *http.Client, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		return client
	}
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	copy := *client
	copy.Transport = providerResponseHeaderTimeoutTransport{base: base, timeout: timeout}
	return &copy
}

type providerResponseHeaderTimeoutTransport struct {
	base    http.RoundTripper
	timeout time.Duration
}

func (t providerResponseHeaderTimeoutTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(request.Context())
	deadline := time.Now().Add(t.timeout)

	var mu sync.Mutex
	timerDone := make(chan struct{})
	var timeoutErr *protocol.ProviderPhaseTimeoutError
	finished := false
	timer := time.AfterFunc(t.timeout, func() {
		mu.Lock()
		if !finished && ctx.Err() == nil {
			timeoutErr = &protocol.ProviderPhaseTimeoutError{Phase: protocol.ProviderTimeoutResponseHeader, Timeout: t.timeout, Cause: context.DeadlineExceeded}
		}
		cause := timeoutErr
		mu.Unlock()
		if cause != nil {
			cancel(cause)
		}
		close(timerDone)
	})

	request = request.WithContext(ctx)
	bodyCloseDone := make(chan struct{})
	stopCloseBody := context.AfterFunc(ctx, func() {
		if request.Body != nil {
			_ = request.Body.Close()
		}
		close(bodyCloseDone)
	})
	response, err := t.base.RoundTrip(request)
	if !stopCloseBody() {
		<-bodyCloseDone
	}
	mu.Lock()
	finished = true
	if timeoutErr == nil && ctx.Err() == nil && time.Until(deadline) <= 0 {
		timeoutErr = &protocol.ProviderPhaseTimeoutError{Phase: protocol.ProviderTimeoutResponseHeader, Timeout: t.timeout, Cause: context.DeadlineExceeded}
	}
	stopped := timer.Stop()
	timedOut := timeoutErr
	mu.Unlock()
	if !stopped {
		<-timerDone
	}
	if timedOut != nil {
		if response != nil {
			_ = response.Body.Close()
		}
		cancel(timedOut)
		return nil, timedOut
	}
	if err != nil || response == nil || response.Body == nil {
		cancel(err)
	} else {
		response.Body = cancelOnCloseReadCloser{ReadCloser: response.Body, cancel: func() { cancel(nil) }}
	}
	return response, err
}

type cancelOnCloseReadCloser struct {
	io.ReadCloser
	cancel func()
}

func (r cancelOnCloseReadCloser) Close() error {
	err := r.ReadCloser.Close()
	r.cancel()
	return err
}

func (t providerResponseHeaderTimeoutTransport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}
