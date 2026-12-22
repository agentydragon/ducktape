module

@[expose] public section

namespace CoreJS.LinkedBehavior

/-- Verdict levels, strongest first. Each semantics defines its own evidence
for these levels. The CLI reports `label` in the `guarantee` field. -/
inductive Strength where
  /-- Equal runs at every bound, in every outcome and state. -/
  | allOutcomes
  /-- Equal normal and throwing endings and equal observable effects up to a stop. -/
  | upToStop
  /-- Equal normal and throwing endings. Runs that stop are unconstrained. -/
  | endings
  deriving DecidableEq, Repr

def Strength.label : Strength → String
  | .allOutcomes => "all-outcomes"
  | .upToStop => "up-to-stop"
  | .endings => "endings"

/-- The weaker of two strengths. -/
def Strength.meet : Strength → Strength → Strength
  | .endings, _ | _, .endings => .endings
  | .upToStop, _ | _, .upToStop => .upToStop
  | .allOutcomes, .allOutcomes => .allOutcomes

theorem Strength.meet_comm (s t : Strength) : s.meet t = t.meet s := by
  cases s <;> cases t <;> rfl

end CoreJS.LinkedBehavior

end
