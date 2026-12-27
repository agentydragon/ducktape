module

public import CoreJS.Syntax.Fragment
public import CoreJS.Equivalence.ScheduleLaws

public section

namespace CoreJS

namespace OrderedRows

variable {w : World} (run : List LinkedUnit → M w Unit) (exec : Env → Stmt → M w Flow)
    (cons : ∀ u us, run (u :: us) = (inRegion u.id (exec u.env u.stmt) >>= fun _ => run us))

include cons

/-- Split a linked schedule without assuming any step succeeds.
An abrupt prefix propagates; only its normal state reaches the suffix. -/
theorem append (nil : run [] = pure ()) (pre tail : List LinkedUnit) :
    run (pre ++ tail) = (run pre >>= fun _ => run tail) := by
  induction pre with
  | nil => rw [List.nil_append, nil, pure_bind]
  | cons u us ih => rw [List.cons_append, cons, cons u us, ih, bind_assoc]

/-- At a budget where every inert statement returns, a root run can skip
those rows. A successful active row restores the root for the suffix. -/
theorem filterInert (idle : ∀ u : LinkedUnit, u.stmt.inert = true → exec u.env u.stmt = pure .normal)
    (us : List LinkedUnit) (s : State w) (root : s.region = 0) :
    run us s = run (us.filter fun u => !u.stmt.inert) s := by
  refine ScheduleLaws.filterIdle run _ cons (fun u => u.stmt.inert) ?_ ?_ us s root
  · intro u h t ht
    rw [idle u h]
    change Res.ok Flow.normal { t with region := 0 } = .ok .normal t
    cases t
    simp_all
  · intro u t f next _ ran
    obtain ⟨_, _, rfl⟩ := inRegion_ok_state ran
    rfl

end OrderedRows
end CoreJS

end
