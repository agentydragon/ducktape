module

public import Operations.FixedLayoutContract
public import Operations.OrderedExecution
public import EsmSplit.CoreJS.CapturedRun
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.AlignedScalarRows

open CoreJS CoreJS.LinkedBehavior

/-- Every actual row participates, including the inert ones. The default merely
totalizes the function outside the source IDs: permutation and nodup are checked. -/
def rowAt (rows : List LinkedUnit) (id : Nat) : LinkedUnit :=
  (rows.find? (fun u => u.id == id)).getD (id, .expr .undef, ⟨[], .undef, none⟩)

def ids (rows : List LinkedUnit) : List Nat := rows.map (·.id)

/-- SameUnits checks ID, complete statement, receiver, home and every free
binding. It suffices for the recursive evaluator. For the machine, compatible
also checks that a changed scope supports the statement, and sameStart checks
the first tick on the full schedule. No row is removed at low fuel. -/
structure Side (actual : List LinkedUnit) (row : Nat → LinkedUnit) : Prop where
  units : SameUnits actual ((ids actual).map row)
  supported : OrderedMachine.compatible actual ((ids actual).map row) = true
  start : OrderedMachine.sameStart actual ((ids actual).map row) = true

def side? (actual : List LinkedUnit) (row : Nat → LinkedUnit) : Option (PLift (Side actual row)) := do
  let common := (ids actual).map row
  let ⟨units⟩ ← sameUnits? actual common
  if supported : OrderedMachine.compatible actual common then
    if start : OrderedMachine.sameStart actual common then
      return ⟨⟨units, supported, start⟩⟩
    else none
  else none

theorem Side.eval {us row} (side : Side us row) (n : Nat) :
    (runUnits n us : M w Unit) = runUnits n ((ids us).map row) := runUnits_same n side.units

theorem Side.machine {us row} (side : Side us row) (n : Nat) (s : State w) :
    Machine.runUnits n us s = Machine.runUnits n ((ids us).map row) s := by
  apply OrderedMachine.runUnits_from_two _ _ n (fun _ => side.start)
  · cases us <;> rfl
  · intro k
    exact congrFun (OrderedMachine.runTwo side.units side.supported k) s

def sourceRows (pair : CheckedProbePair p q) := unitsOf pair.before.linked
def targetRows (pair : CheckedProbePair p q) := unitsOf pair.after.linked
def row (pair : CheckedProbePair p q) := rowAt (sourceRows pair)
def source (pair : CheckedProbePair p q) := ids (sourceRows pair)
def target (pair : CheckedProbePair p q) := ids (targetRows pair)

/-- The two unequal schedules share an initial store and entry live addresses.
Both complete orders contain exactly the same distinct original IDs. Neither
a permutation nor this alignment proves that exchanging their actions is safe. -/
structure Alignment (pair : CheckedProbePair p q) : Prop where
  ready : pair.before.ready = pair.after.ready
  exports : SameExports p q
  sourceUnique : (source pair).Nodup
  targetUnique : (target pair).Nodup
  order : (source pair).Perm (target pair)
  left : Side (sourceRows pair) (row pair)
  right : Side (targetRows pair) (row pair)

/-- Check occurrence coverage after ready state and exports, before either
row comparison. The caller may retain the witness for its schedule scan. -/
def checkWith (pair : CheckedProbePair p q) {C : Prop}
    (cover : Unit → Except String (PLift (C ∧ (source pair).Nodup ∧ (source pair).Perm (target pair)))) :
    Except String (PLift (Alignment pair ∧ C)) := do
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready | throw "different initialized links"
  if exports : exportsMatchFrom pair.before pair.after then
    let ⟨⟨evidence, left, perm⟩⟩ ← cover ()
    let some ⟨a⟩ := side? (sourceRows pair) (row pair) | throw "source row mismatch"
    let some ⟨b⟩ := side? (targetRows pair) (row pair) | throw "candidate row mismatch"
    return ⟨⟨⟨ready, pair.sameExports exports, left, perm.nodup_iff.mp left, perm, a, b⟩, evidence⟩⟩
  else throw "changed entry exports"

def check (pair : CheckedProbePair p q) : Except String (PLift (Alignment pair)) := do
  let ⟨h⟩ ← checkWith pair (C := True) fun _ => do
    let .isTrue left := (inferInstance : Decidable (source pair).Nodup) | throw "duplicate source occurrence"
    unless (target pair).Nodup do throw "duplicate target occurrence"
    let .isTrue perm := (inferInstance : Decidable ((source pair).Perm (target pair))) | throw "different occurrence sets"
    return ⟨⟨trivial, left, perm⟩⟩
  return ⟨h.1⟩

private theorem linked {p w d} (probe : CheckedLink p World.probe []) (actual : CheckedLink p w d) :
    actual.linked = probe.linked ∧ actual.ready = linkState w d probe.ready :=
  Res.ok.inj (actual.equation.symm.trans (link_from_probe probe w d))

/-- Supply the exchange on the one row function at the original bound. Transport
from each true link first, so row scopes need only agree on the relevant cells. -/
def exactLayout {ps p q} {pair : CheckedProbePair p q} (a : Alignment pair)
    (exchange : ∀ w, HostPromise.Worlds ps w → ∀ d n,
      let s := linkState w d pair.before.ready
      runUnits n ((source pair).map (row pair)) s = runUnits n ((target pair).map (row pair)) s) :
    FixedLayout.Exact ps p q where
  pair := pair
  exports := a.exports
  rows := by
    intro w hw d n l r
    obtain ⟨ls, lr⟩ := linked pair.before l
    obtain ⟨rs, rr⟩ := linked pair.after r
    rw [ls, rs, lr, rr, ← a.ready]
    exact (congrFun (a.left.eval n) _).trans ((exchange w hw d n).trans (congrFun (a.right.eval n) _).symm)

theorem checkpoint {p q} {pair : CheckedProbePair p q} (a : Alignment pair) (w : World) (d : Display) (n : Nat)
    (exchange : let s := linkState w d pair.before.ready
      Machine.runUnits n ((source pair).map (row pair)) s = Machine.runUnits n ((target pair).map (row pair)) s) :
    beforeJobs w d n p = beforeJobs w d n q := by
  simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d, ← a.ready]
  exact (a.left.machine n _).trans (exchange.trans (a.right.machine n _).symm)

end EsmSplit.Approaches.Operations.AlignedScalarRows

end
