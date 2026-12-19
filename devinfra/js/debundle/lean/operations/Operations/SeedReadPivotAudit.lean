module

public import Operations.MixedSeedPivotAudit
public import Operations.SeedReadPivot

public section

namespace EsmSplit.Approaches.Operations.SeedReadPivot

open CoreJS CoreJS.LinkedBehavior

/-- The old placement verdict still has a test-only consumer in LegacyHolds. -/
theorem Checked.holds {pair : CheckedProbePair p q} (h : Checked pair) (ps : List HostPromise) :
    Strength.upToStop.Holds (HostPromise.Worlds ps) p q :=
  h.rows.holds h.initial ps

end EsmSplit.Approaches.Operations.SeedReadPivot
end
