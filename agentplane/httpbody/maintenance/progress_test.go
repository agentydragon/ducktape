package maintenance

import (
	"testing"
	"time"
)

func TestScanETAUsesSeparatePhaseRates(t *testing.T) {
	phases := []scanPhase{
		{total: 1000, done: 900, elapsed: 9 * time.Second},
		{total: 1000, done: 100, elapsed: 100 * time.Second},
	}
	_, done, elapsed := scanTotals(phases)
	got := estimateScanSeconds(phases, elapsed.Seconds()/float64(done))
	if got != 901 {
		t.Fatalf("estimated %g seconds, want 901", got)
	}
}

func TestScanETAFallsBackBeforeObservingPhase(t *testing.T) {
	phases := []scanPhase{
		{total: 100, done: 120, elapsed: 60 * time.Second},
		{total: 100},
	}
	_, done, elapsed := scanTotals(phases)
	got := estimateScanSeconds(phases, elapsed.Seconds()/float64(done))
	if got != 50 {
		t.Fatalf("estimated %g seconds, want 50", got)
	}
}
