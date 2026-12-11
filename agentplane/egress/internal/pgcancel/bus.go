// Package pgcancel routes PostgreSQL cancellation requests to live sessions.
package pgcancel

import (
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/database"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
)

// Bus routes cancellation requests to the replica that owns each live PostgreSQL session.
// Only an authenticated encrypted notification crosses replicas; upstream cancellation keys and
// the sessions' real passwords never enter the database or a notification.
type Bus struct {
	db        *sql.DB
	hub       *wakeups.Hub
	aead      cipher.AEAD
	timeout   time.Duration
	limit     int
	dropped   atomic.Uint64
	mu        sync.Mutex
	entries   map[uint64]cancelEntry
	queue     chan queuedCancel
	ctx       context.Context
	cancel    context.CancelFunc
	stopWatch func()
	workers   sync.WaitGroup
	closeOnce sync.Once
}

type cancelEntry struct {
	name, uid string
	cancel    func(context.Context)
}

type cancelNotice struct {
	Key      uint64    `json:"k"`
	Name     string    `json:"n"`
	UID      string    `json:"u"`
	Deadline time.Time `json:"d"`
}

type queuedCancel struct {
	send     func(context.Context)
	deadline time.Time
}

const (
	cancelChannel    = "agentplane_egress_pg_cancel"
	maxCancelWorkers = 32
)

// NewBus opens an independent listener. limit bounds live registrations and queued
// cancellations, workers bounds concurrent upstream I/O, and timeout bounds each cancellation.
// No database rows or long-lived secrets are added.
func NewBus(ctx context.Context, db *sql.DB, databaseURL string, caKey crypto.PrivateKey, limit, workers int, timeout, reconnectMin, reconnectMax time.Duration) (*Bus, error) {
	if ctx == nil || db == nil || limit <= 0 || workers <= 0 || workers > maxCancelWorkers || workers > limit || timeout <= 0 || reconnectMin <= 0 || reconnectMax < reconnectMin {
		return nil, errors.New("cancel bus requires database, positive capacity, 1 to 32 workers within capacity, and positive timeouts")
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(caKey)
	if err != nil {
		return nil, errors.New("cancel bus cannot derive key from proxy CA")
	}
	key := sha256.Sum256(append([]byte("agentplane-egress-postgres-cancel-v1\x00"), encoded...))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	dsn, err := database.URL(databaseURL, "agentplane-egress-postgres-cancel")
	if err != nil {
		return nil, err
	}
	hub, err := wakeups.ListenWithReconnect(ctx, dsn, reconnectMin, reconnectMax, cancelChannel)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("PostgreSQL cancellation listener startup: %w", ctx.Err())
		}
		return nil, errors.New("cannot listen for PostgreSQL cancellations")
	}
	connected := time.NewTicker(10 * time.Millisecond)
	defer connected.Stop()
	for {
		if err := ctx.Err(); err != nil {
			_ = hub.Close()
			return nil, fmt.Errorf("PostgreSQL cancellation listener startup: %w", err)
		}
		if hub.Connected() {
			break
		}
		select {
		case <-ctx.Done():
			_ = hub.Close()
			return nil, fmt.Errorf("PostgreSQL cancellation listener startup: %w", ctx.Err())
		case <-connected.C:
		}
	}
	busCtx, cancel := context.WithCancel(context.Background())
	bus := &Bus{
		db: db, hub: hub, aead: aead, timeout: timeout, limit: limit,
		entries: make(map[uint64]cancelEntry), queue: make(chan queuedCancel, limit),
		ctx: busCtx, cancel: cancel,
	}
	_, bus.stopWatch, err = hub.SubscribePayload(cancelChannel, bus.enqueue)
	if err != nil {
		cancel()
		_ = hub.Close()
		return nil, errors.New("cannot subscribe to PostgreSQL cancellations")
	}
	for i := 0; i < workers; i++ {
		bus.workers.Add(1)
		go bus.work()
	}
	return bus, nil
}

// enqueue validates the notification and hands it to a bounded worker queue. The wakeup hub calls
// this synchronously while dispatching notifications, so it must never wait for a worker.
func (b *Bus) enqueue(payload string) {
	if b.ctx.Err() != nil {
		return
	}
	var notice cancelNotice
	raw, err := base64.RawStdEncoding.DecodeString(payload)
	if err != nil || len(raw) < b.aead.NonceSize() {
		return
	}
	plain, err := b.aead.Open(nil, raw[:b.aead.NonceSize()], raw[b.aead.NonceSize():], []byte(cancelChannel))
	if err != nil || json.Unmarshal(plain, &notice) != nil {
		return
	}
	b.mu.Lock()
	entry, exists := b.entries[notice.Key]
	b.mu.Unlock()
	now := time.Now()
	if !exists || entry.name != notice.Name || entry.uid != notice.UID || !now.Before(notice.Deadline) {
		return
	}
	select {
	case <-b.ctx.Done():
	case b.queue <- queuedCancel{send: entry.cancel, deadline: earliestDeadline(notice.Deadline, now.Add(b.timeout))}:
	default:
		if b.dropped.Add(1) == 1 {
			slog.Warn("dropping PostgreSQL cancellation; worker queue is saturated", "queue_capacity", cap(b.queue), "action", "increase cancel_capacity or reduce upstream cancellation latency")
		}
	}
}

func (b *Bus) work() {
	defer b.workers.Done()
	for {
		if b.ctx.Err() != nil {
			return
		}
		select {
		case <-b.ctx.Done():
			return
		case cancel := <-b.queue:
			if len(b.queue) == 0 {
				if dropped := b.dropped.Swap(0); dropped > 0 {
					slog.Warn("PostgreSQL cancellation worker queue recovered after dropping notifications", "dropped_notifications", dropped)
				}
			}
			ctx, done := context.WithDeadline(b.ctx, cancel.deadline)
			if ctx.Err() == nil {
				cancel.send(ctx)
			}
			done()
		}
	}
}

// Cap a received deadline by the local budget as well, in case replica clocks differ.
func earliestDeadline(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// Register gives a session a random, identity-bound handle. Removing the registration invalidates it.
func (b *Bus) Register(name, uid string, cancel func(context.Context)) (uint32, uint32, func(), error) {
	if name == "" || uid == "" || cancel == nil || b.ctx.Err() != nil || !b.hub.Connected() {
		return 0, 0, nil, errors.New("cancellation bus unavailable")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.entries) >= b.limit {
		return 0, 0, nil, errors.New("cancellation capacity exhausted")
	}
	for {
		var bytes [8]byte
		if _, err := io.ReadFull(rand.Reader, bytes[:]); err != nil {
			return 0, 0, nil, err
		}
		key := binary.BigEndian.Uint64(bytes[:])
		if _, exists := b.entries[key]; exists {
			continue
		}
		b.entries[key] = cancelEntry{name: name, uid: uid, cancel: cancel}
		var once sync.Once
		cleanup := func() { once.Do(func() { b.mu.Lock(); delete(b.entries, key); b.mu.Unlock() }) }
		return uint32(key >> 32), uint32(key), cleanup, nil
	}
}

// Cancel sends a private authenticated notification to all proxy replicas. Only the owning replica
// can map the handle to an upstream cancellation, and only for the Identity that opened the session.
func (b *Bus) Cancel(ctx context.Context, name, uid string, pid, secret uint32) error {
	if name == "" || uid == "" || b.ctx.Err() != nil || !b.hub.Connected() {
		return errors.New("cancellation bus unavailable")
	}
	bounded, done := context.WithTimeout(ctx, b.timeout)
	defer done()
	deadline, _ := bounded.Deadline()
	plain, err := json.Marshal(cancelNotice{Key: uint64(pid)<<32 | uint64(secret), Name: name, UID: uid, Deadline: deadline})
	if err != nil {
		return err
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	payload := b.aead.Seal(nonce, nonce, plain, []byte(cancelChannel))
	_, err = b.db.ExecContext(bounded, "SELECT pg_notify($1, $2)", cancelChannel, base64.RawStdEncoding.EncodeToString(payload))
	return err
}

func (b *Bus) Close() {
	b.closeOnce.Do(func() {
		b.cancel()
		b.stopWatch()
		_ = b.hub.Close()
	})
	b.workers.Wait()
}
