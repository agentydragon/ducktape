module

public import Operations.PropertyRead
public import Operations.StableProjectionAudit

public section

namespace EsmSplit.Approaches.Operations.PropertyRead

open CoreJS CoreJS.LinkedBehavior

/-- Use the descriptor, live destination and actual candidate order checked by
the machine. The evaluator uses the original initializer at its own fuel. -/
theorem Rows.runs {ps ready us vs} (rows : Rows ps ready us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready us vs := by
  obtain ⟨a, b, rfl, seen, tail⟩ := rows.comparison.rows
  intro w hw d n
  rw [← runUnits_same n tail]
  cases seen with
  | inl first => exact StableRead.firstRuns first w hw d n
  | inr back => exact (StableRead.firstRuns back w hw d n).symm

end EsmSplit.Approaches.Operations.PropertyRead

end
