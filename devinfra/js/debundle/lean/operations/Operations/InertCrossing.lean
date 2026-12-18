module

public import Operations.AlignedScalarRows
public import EsmSplit.CoreJS.OrderedRun

@[expose] public section

namespace EsmSplit.Approaches.Operations.InertCrossing

open CoreJS CoreJS.LinkedBehavior AlignedScalarRows

/-- The alignment retains every occurrence, including the inert ones, and
proves that the full ID lists are permutations. Only inert occurrences may
cross other rows: the subsequence of all other IDs must stay identical. -/
def active (r : Nat → LinkedUnit) (xs : List Nat) :=
  xs.filter fun i => !(r i).stmt.inert

private theorem activeRows (r : Nat → LinkedUnit) (xs : List Nat) :
    (xs.map r).filter (fun u => !u.stmt.inert) = (active r xs).map r := by
  induction xs with
  | nil => rfl
  | cons i xs ih =>
    by_cases idle : (r i).stmt.inert = true <;> simp_all [active]

structure Witness (pair : CheckedProbePair p q) : Prop where
  aligned : Alignment pair
  same : active (row pair) (source pair) = active (row pair) (target pair)
  start : OrderedMachine.sameStart ((source pair).map (row pair)) ((target pair).map (row pair)) = true

def check (pair : CheckedProbePair p q) : Except String (PLift (Witness pair)) := do
  let ⟨aligned⟩ ← AlignedScalarRows.check pair
  let .isTrue same := decEq (active (row pair) (source pair)) (active (row pair) (target pair))
    | throw "changed non-inert order"
  if start : OrderedMachine.sameStart ((source pair).map (row pair)) ((target pair).map (row pair)) then
    return ⟨⟨aligned, same, start⟩⟩
  else throw "different first machine transition"

private theorem equalRuns {us vs : List LinkedUnit}
    (perm : us.Perm vs)
    (same : us.filter (fun u => !u.stmt.inert) = vs.filter (fun u => !u.stmt.inert))
    (start : OrderedMachine.sameStart us vs = true) (n : Nat) (s : State w) (root : s.region = 0) :
    runUnits n us s = runUnits n vs s ∧ Machine.runUnits n us s = Machine.runUnits n vs s := by
  have len := perm.length_eq
  constructor
  · cases us <;> cases vs
    · rfl
    · simp at len
    · simp at len
    · exact HoistedFunctionLink.runUnits_same_active n s (by simp) (by simp) same
  · apply OrderedMachine.runUnits_from_two _ _ n (fun _ => start)
    · cases us <;> cases vs <;> simp_all
    · intro k
      rw [OrderedMachine.filter_inert k us s root, OrderedMachine.filter_inert k vs s root, same]

variable {pair : CheckedProbePair p q}

theorem Witness.runs (h : Witness pair) (w : World) (d : Display) (n : Nat) :
    let a := (source pair).map (row pair)
    let b := (target pair).map (row pair)
    let s := linkState w d pair.before.ready
    runUnits n a s = runUnits n b s ∧ Machine.runUnits n a s = Machine.runUnits n b s :=
  equalRuns (h.aligned.order.map (row pair))
    ((activeRows _ _).trans ((congrArg (List.map (row pair)) h.same).trans (activeRows _ _).symm))
    h.start n (linkState w d pair.before.ready) pair.before.ready_root

def Witness.exactLayout (h : Witness pair) (ps : List HostPromise) : FixedLayout.Exact ps p q :=
  AlignedScalarRows.exactLayout h.aligned fun w _ d n => (h.runs w d n).1

theorem Witness.checkpoint (h : Witness pair) (w : World) (d : Display) (n : Nat) :
    beforeJobs w d n p = beforeJobs w d n q :=
  AlignedScalarRows.checkpoint h.aligned w d n (h.runs w d n).2

end EsmSplit.Approaches.Operations.InertCrossing
end
