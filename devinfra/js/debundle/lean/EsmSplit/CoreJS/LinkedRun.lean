module

public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.LinkWorld

public section

namespace CoreJS.LinkedBehavior

/-- Lift equality on the active units through the actual links. At zero
fuel the original full schedules govern exhaustion. At positive fuel the
runner supplies its own inert-row law on a root store. -/
theorem CheckedProbePair.run_of_active {source candidate : Program} (pair : CheckedProbePair source candidate)
    (ready : pair.before.ready = pair.after.ready) (root : pair.before.ready.region = 0)
    (empty : (unitsOf pair.before.linked).isEmpty = (unitsOf pair.after.linked).isEmpty)
    (w : World) (display : Display) (run : Nat → List LinkedUnit → M w Unit)
    (zero : ∀ units s, run 0 units s = if units.isEmpty then .ok () s else .fuel)
    (filter : ∀ n units (s : State w), s.region = 0 →
      run (n+1) units s = run (n+1) (units.filter fun u => !u.stmt.inert) s)
    (fuel : Nat)
    (active : ∀ n, run (n+1) ((unitsOf pair.before.linked).filter fun u => !u.stmt.inert)
        (linkState w display pair.before.ready) =
      run (n+1) ((unitsOf pair.after.linked).filter fun u => !u.stmt.inert)
        (linkState w display pair.before.ready)) :
    (link source >>= fun linked => run fuel (unitsOf linked)) (initialState w source.regions display) =
      (link candidate >>= fun linked => run fuel (unitsOf linked)) (initialState w candidate.regions display) := by
  simp only [M.bind_apply, link_from_probe pair.before w display, link_from_probe pair.after w display]
  rw [← ready]
  cases fuel with
  | zero => rw [zero, zero, empty]
  | succ n =>
    rw [filter n (unitsOf pair.before.linked) _ root, filter n (unitsOf pair.after.linked) _ root]
    exact active n

end CoreJS.LinkedBehavior

end
