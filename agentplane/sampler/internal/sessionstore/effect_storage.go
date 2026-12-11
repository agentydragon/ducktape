package sessionstore

import (
	"context"
	"errors"
)

// CheckEffectReadiness refuses to start a reader that would mistake a missing
// raw result for an unresolved effect. Pre-cutover writers must already mirror
// both the payload and its control metadata.
func (s *Store) CheckEffectReadiness(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	var ready bool
	if err := s.db.QueryRowContext(ctx, `SELECT sampler_effect_backfill_ready()`).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return errors.New("sampler effect storage has missing raw requests or typed intent kinds")
	}
	return nil
}
