module

public import Operations.ExchangeCut
public import Operations.MachineGuardedRegistration

@[expose] public section

namespace EsmSplit.Approaches.Operations.PrefixOutcomes

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {p q : Program} {w : World} {d : Display} {n : Nat}

/-- Reverse the same proof; no second exchange search or target run. -/
def reverse (cut : ExchangeCut.Checked p q) : ExchangeCut.Checked q p where
  pair := ⟨cut.pair.after, cut.pair.before⟩
  ready := cut.ready.symm
  left := cut.right
  right := cut.left
  tail := cut.tail
  source := cut.target
  target := cut.source
  runs := by
    change ExactProjectedSwap.EqualRuns cut.pair.after.ready cut.right cut.left
    rw [← cut.ready]
    exact fun world display fuel => (cut.runs world display fuel).symm

theorem reaches_iff (cut : ExchangeCut.Checked p q) {id : Nat} {c : OpenCall w} {s : State w}
    (left : id ∉ cut.left.map LinkedUnit.id) (right : id ∉ cut.right.map LinkedUnit.id) :
    Reaches p d callFn n id c s ↔ Reaches q d callFn n id c s :=
  ⟨cut.reaches left, (reverse cut).reaches right⟩

/-- Execute the real captured prefix. Only successful steps can construct
the cursor, including the first request's operand cells. -/
def advance (p : Program) (w : World) (d : Display) (n : Nat) :
    (count : Nat) → (units : List LinkedUnit) → (s : State w) →
    AfterPrefix p d callFn n units s →
    Except String (Σ next : State w, PLift (AfterPrefix p d callFn n (units.drop count) next))
  | 0, _, s, before => .ok ⟨s, ⟨before⟩⟩
  | _ + 1, [], _, _ => .error "prefix exceeds schedule"
  | count + 1, u :: rest, s, before =>
    match ran : DirectCallSchedule.run callFn (n + 4) [u] s with
    | .ok () next => advance p w d n count rest next (before.runUnit ran)
    | _ => .error "prefix did not finish"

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
