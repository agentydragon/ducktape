// Package wakeups tells replica-local readers that the rows they follow may have changed.
//
// A NOTIFY carries a routing key and the committed rows stay the authority: a woken reader re-reads what it follows,
// so commits on any replica, and commits made while the LISTEN connection was down, are read from the tables.
// Re-establishing the connection wakes every channel for the same reason.
package wakeups

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/lib/pq"
)

// Hub follows NOTIFY channels on one LISTEN connection and fans each out to its subscribers.
type Hub struct {
	listener       *pq.Listener
	listenerDialer *listenerDialer
	connected      atomic.Bool
	generation     atomic.Uint64
	mu             sync.Mutex
	channels       map[string]*channelSubscribers
}

// listenerDialer owns sockets opened by lib/pq so Hub.Close can interrupt both a blocked
// connection handshake and an established connection before waiting on lib/pq's listener lock.
type listenerDialer struct {
	mu          sync.Mutex
	closed      bool
	nextDialID  uint64
	dials       map[uint64]context.CancelFunc
	connections map[*listenerConn]struct{}
}

type listenerConn struct {
	net.Conn
	owner *listenerDialer
	once  sync.Once
}

func newListenerDialer() *listenerDialer {
	return &listenerDialer{
		dials: make(map[uint64]context.CancelFunc), connections: make(map[*listenerConn]struct{}),
	}
}

func (d *listenerDialer) Dial(network, address string) (net.Conn, error) {
	return d.DialContext(context.Background(), network, address)
}

func (d *listenerDialer) DialTimeout(network, address string, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return d.DialContext(ctx, network, address)
}

func (d *listenerDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	dialCtx, cancel := context.WithCancel(ctx)
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		cancel()
		return nil, net.ErrClosed
	}
	d.nextDialID++
	dialID := d.nextDialID
	d.dials[dialID] = cancel
	d.mu.Unlock()

	connection, err := (&net.Dialer{}).DialContext(dialCtx, network, address)
	d.mu.Lock()
	delete(d.dials, dialID)
	if err != nil {
		d.mu.Unlock()
		cancel()
		return nil, err
	}
	if d.closed || dialCtx.Err() != nil {
		d.mu.Unlock()
		cancel()
		_ = connection.Close()
		return nil, net.ErrClosed
	}
	tracked := &listenerConn{Conn: connection, owner: d}
	d.connections[tracked] = struct{}{}
	d.mu.Unlock()
	cancel()
	return tracked, nil
}

func (c *listenerConn) Close() error {
	var err error
	c.once.Do(func() {
		err = c.Conn.Close()
		c.owner.mu.Lock()
		delete(c.owner.connections, c)
		c.owner.mu.Unlock()
	})
	return err
}

func (d *listenerDialer) Close() {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	cancels := make([]context.CancelFunc, 0, len(d.dials))
	for _, cancel := range d.dials {
		cancels = append(cancels, cancel)
	}
	connections := make([]*listenerConn, 0, len(d.connections))
	for connection := range d.connections {
		connections = append(connections, connection)
	}
	d.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	for _, connection := range connections {
		_ = connection.Close()
	}
}

type channelSubscribers struct {
	all      signals
	byKey    map[string]signals
	keyGaps  map[chan struct{}]chan struct{}
	payloads map[chan struct{}]func(string)
}

type signals map[chan struct{}]struct{}

func (s signals) wake() {
	for signal := range s {
		select {
		case signal <- struct{}{}:
		default:
		}
	}
}

func newHub(channels ...string) *Hub {
	h := &Hub{channels: make(map[string]*channelSubscribers, len(channels))}
	for _, name := range channels {
		h.channels[name] = &channelSubscribers{
			all:      make(signals),
			byKey:    make(map[string]signals),
			keyGaps:  make(map[chan struct{}]chan struct{}),
			payloads: make(map[chan struct{}]func(string)),
		}
	}
	return h
}

func (h *Hub) channel(name string) (*channelSubscribers, error) {
	if subscribers := h.channels[name]; subscribers != nil {
		return subscribers, nil
	}
	return nil, fmt.Errorf("not listening to channel %q", name)
}

// Listen opens the LISTEN connection to dsn and returns once it listens to every channel, or fails when ctx
// ends first. It reconnects by itself after that; Close ends it.
func Listen(ctx context.Context, dsn string, channels ...string) (*Hub, error) {
	hub := newHub(channels...)
	hub.listenerDialer = newListenerDialer()
	connected := make(chan struct{}, 1)
	hub.listener = pq.NewDialListener(hub.listenerDialer, postgres.DriverURL(dsn), time.Second, 30*time.Second, func(event pq.ListenerEventType, err error) {
		hub.observeConnectionEvent(event)
		if hub.Connected() {
			select {
			case connected <- struct{}{}:
			default:
			}
		}
		if err != nil {
			// The error text can carry the connection string; the type and SQLSTATE name the failure.
			slog.Warn("PostgreSQL listener event failed", "event", event, "error_type", fmt.Sprintf("%T", err), "sqlstate", sqlState(err))
		}
	})
	listening := make(chan error, 1)
	go func() {
		for _, channel := range channels {
			if err := hub.listener.Listen(channel); err != nil {
				listening <- err
				return
			}
		}
		listening <- nil
	}()
	select {
	case err := <-listening:
		if err != nil {
			_ = hub.Close()
			return nil, err
		}
	case <-ctx.Done():
		// Close sockets before lib/pq takes its lock, which may be held while it sets up a connection.
		_ = hub.Close()
		return nil, ctx.Err()
	}
	go hub.fanOut()
	// lib/pq may let Listen finish before emitting the connection event.
	for !hub.Connected() {
		select {
		case <-connected:
		case <-ctx.Done():
			_ = hub.Close()
			return nil, ctx.Err()
		}
	}
	return hub, nil
}

// SubscribePayload calls enqueue synchronously for every committed payload on channel.
// enqueue must return promptly (for example, workqueue.Add), and must not call Hub methods.
// Unlike a bounded channel, this hands off every key without dropping distinct payloads.
// The returned signal coalesces connection changes that may have lost payloads.
func (h *Hub) SubscribePayload(channel string, enqueue func(string)) (<-chan struct{}, func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	subs, err := h.channel(channel)
	if err != nil {
		return nil, nil, err
	}
	gap := make(chan struct{}, 1)
	subs.payloads[gap] = enqueue
	return gap, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(subs.payloads, gap)
	}, nil
}

// SubscribeKey receives notifications whose payload is exactly one of keys, coalesced into one signal.
// On listener loss or reconnect it is also woken so the reader can discard stale state and establish a
// fresh snapshot.
func (h *Hub) SubscribeKey(channel string, keys ...string) (<-chan struct{}, func(), error) {
	return h.subscribeKey(channel, nil, keys)
}

// SubscribeKeyWithRescan separates keyed notifications from connection changes
// that require a rescan. Both signals coalesce independently.
func (h *Hub) SubscribeKeyWithRescan(channel string, keys ...string) (notify, rescan <-chan struct{}, end func(), err error) {
	gap := make(chan struct{}, 1)
	notify, end, err = h.subscribeKey(channel, gap, keys)
	if err != nil {
		return nil, nil, nil, err
	}
	return notify, gap, end, nil
}

func (h *Hub) subscribeKey(channel string, gap chan struct{}, keys []string) (<-chan struct{}, func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	subs, err := h.channel(channel)
	if err != nil {
		return nil, nil, err
	}
	signal := make(chan struct{}, 1)
	for _, key := range keys {
		if subs.byKey[key] == nil {
			subs.byKey[key] = make(signals)
		}
		subs.byKey[key][signal] = struct{}{}
	}
	if gap != nil {
		subs.keyGaps[signal] = gap
	}
	return signal, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(subs.keyGaps, signal)
		for _, key := range keys {
			delete(subs.byKey[key], signal)
			if len(subs.byKey[key]) == 0 {
				delete(subs.byKey, key)
			}
		}
	}, nil
}

func (h *Hub) observeConnectionEvent(event pq.ListenerEventType) {
	switch event {
	case pq.ListenerEventConnected, pq.ListenerEventReconnected:
		h.generation.Add(1)
		h.connected.Store(true)
	case pq.ListenerEventDisconnected, pq.ListenerEventConnectionAttemptFailed:
		h.connected.Store(false)
		h.generation.Add(1)
		// Readers must show that their view may be stale during the reconnect gap,
		// rather than waiting for lib/pq's post-reconnect notification.
		h.wakeAll()
	}
}

// Connected reports the last connection state reported by lib/pq. It is suitable for live status
// frames, while Ping provides an active health check when a caller needs one.
func (h *Hub) Connected() bool { return h.connected.Load() }

// Generation changes on connection loss and establishment. A reader compares it before each
// read to distinguish ordinary keyed wakeups from a reconnect requiring a full snapshot.
func (h *Hub) Generation() uint64 { return h.generation.Load() }

func sqlState(err error) string {
	if failure, ok := err.(*pq.Error); ok {
		return string(failure.Code)
	}
	return ""
}

// Subscribe returns a signal that holds a pending wakeup whenever one of channels was notified, and the function
// that ends the subscription. Wakeups coalesce: a burst of notifications leaves one signal to receive, so a
// reader that clears its signal and then reads the current state never works through a backlog of stale ones.
func (h *Hub) Subscribe(channels ...string) (<-chan struct{}, func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	groups := make([]signals, 0, len(channels))
	for _, name := range channels {
		subs, err := h.channel(name)
		if err != nil {
			return nil, nil, err
		}
		groups = append(groups, subs.all)
	}
	signal := make(chan struct{}, 1)
	for _, group := range groups {
		group[signal] = struct{}{}
	}
	return signal, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, group := range groups {
			delete(group, signal)
		}
	}, nil
}

// Close ends the LISTEN connection.
func (h *Hub) Close() error {
	if h.listenerDialer != nil {
		h.listenerDialer.Close()
	}
	return h.listener.Close()
}

// Ping is a round trip on the LISTEN connection. It fails while the connection is down or being re-established,
// during which notifications are lost: a service that cannot show stale answers is not ready until it succeeds.
func (h *Hub) Ping() error { return h.listener.Ping() }

func (h *Hub) fanOut() {
	for notification := range h.listener.Notify {
		// The listener sends nil after it reconnected: notifications in between were lost.
		if notification == nil {
			h.wakeAll()
			continue
		}
		h.notify(notification.Channel, notification.Extra)
	}
}

func (h *Hub) notify(channel, key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if subs := h.channels[channel]; subs != nil {
		subs.all.wake()
		for _, enqueue := range subs.payloads {
			enqueue(key)
		}
		subs.byKey[key].wake()
	}
}

func (h *Hub) wakeAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, subs := range h.channels {
		subs.all.wake()
		for gap := range subs.payloads {
			select {
			case gap <- struct{}{}:
			default:
			}
		}
		for _, group := range subs.byKey {
			for signal := range group {
				if gap := subs.keyGaps[signal]; gap != nil {
					signal = gap
				}
				select {
				case signal <- struct{}{}:
				default:
				}
			}
		}
	}
}
