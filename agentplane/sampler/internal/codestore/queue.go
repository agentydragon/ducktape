package codestore

import "context"

// QueueSnapshot counts unclaimed, unfinished cells across all Sessions,
// including cells blocked by a Session's concurrency limit.
func (s *Store) QueueSnapshot(ctx context.Context) (int64, float64, error) {
	row, err := s.q.CodeModeQueueSnapshot(ctx)
	return row.PendingCells, max(0, row.OldestSeconds), err
}
