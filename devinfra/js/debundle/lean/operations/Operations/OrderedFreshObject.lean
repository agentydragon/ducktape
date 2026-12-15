module

public import Operations.OrderedMachine
public import EsmSplit.CoreJS.FreshObject

public section

namespace EsmSplit.Approaches.Operations.OrderedMachine

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink CoreJS.FreshObject

variable {w : World} {p q : Program} {d : Display}

/-- Both checked links prepare the same heap before the first unit.
Use the production trace and FIFO drain, including abrupt exits. This
covers ordered evidence with compatible scopes, not exchange proofs. -/
theorem freshObject (links : OrderedLinks p q) (l : CheckedLink p w d) (r : CheckedLink q w d)
    (ok : compatible (active l) (active r) = true)
    (n : Nat) :
    let fuel := n + 8
    (machineTrace fuel 0 (unitsOf l.linked) (ready l)).finish fuel =
      (machineTrace fuel 0 (unitsOf r.linked) (ready r)).finish fuel := by
  obtain ⟨pair, same, root, _, units, _⟩ := links
  rw [unique l (pair.before.forWorld w d),
      unique r (pair.after.forWorld w d)] at ok ⊢
  have equal : ready (pair.after.forWorld w d) = ready (pair.before.forWorld w d) := by
    simp only [ready, CheckedLink.forWorld, same]
  simp only [GraphTrace.finish, machineTrace_bind, M.bind_apply, equal]
  let start := ready (pair.before.forWorld w d)
  have run : Machine.runUnits true (n + 8) (unitsOf pair.before.linked) start =
      Machine.runUnits true (n + 8) (unitsOf pair.after.linked) start := by
    rw [filter_inert (n+6) (unitsOf pair.before.linked) start root,
      filter_inert (n+6) (unitsOf pair.after.linked) start root,
      run_same (w := w) units ok n]
  simp only [start, CheckedLink.forWorld] at run ⊢
  rw [run]

end EsmSplit.Approaches.Operations.OrderedMachine

end
