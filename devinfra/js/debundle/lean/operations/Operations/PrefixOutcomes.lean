module

public import Operations.Exchange.Cut
public import Operations.Machine.GuardedRegistration

@[expose] public section

namespace EsmSplit.Approaches.Operations.PrefixOutcomes

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {p q : Program} {d : Display} {n : Nat}

/-- Reverse the same proof; no second exchange search or target run. -/
def reverse (cut : ExchangeCut.Checked p q) : ExchangeCut.Checked q p where
  pair := ⟨cut.pair.after, cut.pair.before⟩
  ready := cut.ready.symm
  left := cut.right
  right := cut.left
  tail := cut.tail
  source := cut.target
  target := cut.source
  beforeScope := cut.afterScope
  afterScope := cut.beforeScope
  runs := by
    intro w d n
    change Machine.runUnits _ _ (linkState w d cut.pair.after.ready) =
      Machine.runUnits _ _ (linkState w d cut.pair.after.ready)
    rw [← cut.ready]
    exact (cut.runs w d n).symm

open MachineGuardedRegistration

/-- Both alternatives are mandatory, and use the same linked programs,
display, bound and first request position. -/
def check (cut : ExchangeCut.Checked p q) (world : Bool → World)
    [∀ b, DecidableEq (world b).σ] (d : Display) (n count : Nat) :
    Except String (PLift (∀ b, Branch p q (world b) d n b)) := do
  let ⟨yes⟩ ← checkBranch cut.pair (cut.left.map LinkedUnit.id) (world true) d n count true
  let ⟨no⟩ ← checkBranch cut.pair (cut.left.map LinkedUnit.id) (world false) d n count false
  return ⟨fun b => by cases b; exact no; exact yes⟩

theorem installed {state : GraphState} {actual : Except String Program}
    {output : Program}
    (readback : state.CertifiedOutput actual output)
    {world : Bool → World} [∀ b, DecidableEq (world b).σ]
    (evidence : ∀ b, Branch state.installed state.layout.installed (world b) state.startupDisplay n b) :
    ∀ b, Branch state.installed output (world b) state.startupDisplay n b := by
  rw [readback.target]
  exact evidence

end EsmSplit.Approaches.Operations.PrefixOutcomes

end
