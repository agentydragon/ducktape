module

public import Operations.MixedSeedPivot
public import Operations.Machine.Schedule

public section

namespace EsmSplit.Approaches.Operations.SeedReadPivot

open CoreJS CoreJS.LinkedBehavior

structure Checked (pair : CheckedProbePair p q) : Prop where
  initial : pair.before.ready = pair.after.ready
  exports : SameExports p q
  empty : (unitsOf pair.before.linked).isEmpty = (unitsOf pair.after.linked).isEmpty
  start : OrderedMachine.sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked) = true
  rows : MixedSeedPivot.Rows pair.before.ready (unitsOf pair.before.linked) (unitsOf pair.after.linked)

/-- Check the supplied script against both full schedules. The caller still
checks whether initializer swaps are allowed and whether a throw advances. -/
def check? (work : MachineFamily.Prepared p q) (steps : Option (List Nat))
    (incoming : Thunk (Option (IncomingRegions work.pair.before.ready))) :
    Option (PLift (Checked work.pair)) := do
  let ⟨initial⟩ ← work.initial
  let us := work.rows.before.full
  let vs := work.rows.after.full
  let ⟨rows⟩ ← MixedSeedPivot.rows? work.pair.before.ready incoming (← steps) us vs
  if exports : exportsMatchFrom work.pair.before work.pair.after then
    let .isTrue empty := decEq us.isEmpty vs.isEmpty | none
    let .isTrue start := decEq (OrderedMachine.sameStart us vs) true | none
    return ⟨initial, work.pair.sameExports exports,
      by rw [work.rows.before.all_eq, work.rows.after.all_eq]; exact empty,
      by rw [work.rows.before.all_eq, work.rows.after.all_eq]; exact start,
      work.rows.before.all_eq.symm ▸ work.rows.after.all_eq.symm ▸ rows⟩
  else none

/-- Restore the two short budgets using the original linked rows. A
successful pivot check compares whole states before the job drain. -/
def Checked.machine {pair : CheckedProbePair p q} (h : Checked pair) : MachineFamily.Checked p q where
  sameExports := h.exports
  before := by
    intro w d n
    simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d,
      ← h.initial]
    exact OrderedMachine.runUnits_from_two h.empty (h.rows.machine w trivial d) n (fun _ => h.start)

end EsmSplit.Approaches.Operations.SeedReadPivot
end
