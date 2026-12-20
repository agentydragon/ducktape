module

public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.Modules.LinkWorld

public section

namespace CoreJS.LinkedBehavior

/-- Resume the linked program at the state left by its actual prefix.
Only the empty and cons equations of the chosen evaluator are needed. -/
theorem CheckedLink.run_after_prefix {p : Program} {w : World} {d : Display} (checked : CheckedLink p w d)
    (run : List LinkedUnit → M w Unit) (step : LinkedUnit → M w Flow)
    (nil : run [] = pure ()) (cons : ∀ u us, run (u :: us) = (step u >>= fun _ => run us))
    {pre rest : List LinkedUnit} {s : State w} (units : unitsOf checked.linked = pre ++ rest)
    (ran : run pre checked.ready = .ok () s) :
    (link p >>= fun ms => run (unitsOf ms)) (initialState w p.regions d) = run rest s := by
  have append (xs : List LinkedUnit) : run (xs ++ rest) = (run xs >>= fun _ => run rest) := by
    induction xs with
    | nil => rw [List.nil_append, nil, pure_bind]
    | cons u xs ih => rw [List.cons_append, cons, ih, cons, bind_assoc]
  rw [M.bind_apply, checked.equation]
  change run (unitsOf checked.linked) checked.ready = _
  rw [units, append, M.bind_apply, ran]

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
