package codestore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemetrics"
)

// ErrStoreLimit means the value was not written because it exceeded a configured quota.
var ErrStoreLimit = errors.New("Code Mode saved-value limit exceeded")

// StoreValue resolves a store request after PostgreSQL commits it. Key count
// and byte limits are checked under a per-Session transaction lock, including
// when two supervisors overwrite the same key concurrently.
func (s *Store) StoreValue(ctx context.Context, cell *Cell, key string, value json.RawMessage) error {
	if !utf8.Valid(value) || !json.Valid(value) {
		return errors.New("Code Mode saved value must be UTF-8 JSON")
	}
	encodedKey, err := savedKey(key)
	if err != nil {
		return err
	}
	limits := cell.Start.GetLimits()
	if uint64(len(value)) > limits.GetStoreValueBytes() {
		return fmt.Errorf("%w: bytes per value", ErrStoreLimit)
	}
	var keys, bytes uint64
	err = s.transaction(ctx, "code_mode.store", func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.LockCodeModeValues(ctx, cell.SessionID); err != nil {
			return err
		}
		if err := cellLeases.Fence(ctx, tx, cell.lease); err != nil {
			return err
		}
		usage, err := q.CodeModeValueUsage(ctx, cell.SessionID, encodedKey)
		if err != nil {
			return err
		}
		if usage.ReplacedBytes == 0 && uint64(usage.KeyCount) >= limits.GetStoreSessionKeys() {
			return fmt.Errorf("%w: keys per Session", ErrStoreLimit)
		}
		retained := uint64(usage.TotalBytes - usage.ReplacedBytes)
		charged := uint64(len(value)) + uint64(len(encodedKey))
		if retained > limits.GetStoreSessionBytes() || charged > limits.GetStoreSessionBytes()-retained {
			return fmt.Errorf("%w: bytes per Session", ErrStoreLimit)
		}
		keys = uint64(usage.KeyCount)
		if usage.ReplacedBytes == 0 {
			keys++
		}
		bytes = retained + charged
		return q.UpsertCodeModeValue(ctx, cell.SessionID, encodedKey, value)
	})
	if err == nil {
		codemetrics.ObserveSavedValueBudgets(ctx, keys, limits.GetStoreSessionKeys(), bytes, limits.GetStoreSessionBytes())
	}
	return err
}

// LoadValue returns nil for a missing key and the untouched JSON bytes otherwise.
func (s *Store) LoadValue(ctx context.Context, cell *Cell, key string) (json.RawMessage, error) {
	encodedKey, err := savedKey(key)
	if err != nil {
		return nil, err
	}
	var value json.RawMessage
	err = s.transaction(ctx, "code_mode.load", func(tx *sql.Tx) error {
		if err := cellLeases.Fence(ctx, tx, cell.lease); err != nil {
			return err
		}
		bytes, err := s.q.WithTx(tx).ReadCodeModeValue(ctx, cell.SessionID, encodedKey)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		value = bytes
		return err
	})
	if err != nil {
		return nil, err
	}
	return value, nil
}

// savedKey uses the JSON string spelling so PostgreSQL text can hold escaped
// characters such as NUL that are valid in a JavaScript string.
func savedKey(key string) (string, error) {
	if !utf8.ValidString(key) {
		return "", errors.New("Code Mode saved key must be UTF-8")
	}
	encoded, err := json.Marshal(key)
	return string(encoded), err
}
