module

public import Operations.Machine.Outer.Ordered

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineOuter

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {p q : Program} {w : World} {d : Display} {dispatch : Nat → Call w}
  {fuel : Nat} {l : CheckedLink p w d} {rest : List LinkedUnit} {s t u : State w}

/-- A cut of the captured schedule. Only the prefix has run, and it
includes the effects of all earlier dispatches. At zero or one tick
the schedule uses the original rows instead. -/
def Prefix (dispatch : Nat → Call w) (fuel : Nat) (l : CheckedLink p w d)
    (rest : List LinkedUnit) (s : State w) : Prop :=
  2 ≤ fuel ∧ ∃ pre, executableUnits l = pre ++ rest ∧ run dispatch fuel pre l.ready = .ok () s

theorem Prefix.start (dispatch : Nat → Call w) (l : CheckedLink p w d) (enough : 2 ≤ fuel) :
    Prefix dispatch fuel l (executableUnits l) l.ready :=
  ⟨enough, [], rfl, rfl⟩

theorem Prefix.transfer (links : OrderedLinks p q) (r : CheckedLink q w d)
    (before : Prefix dispatch fuel l rest s) : Prefix dispatch fuel r rest s := by
  obtain ⟨rows, state⟩ := aligned links l r
  unfold Prefix at *
  rwa [← rows, ← state]

theorem Prefix.factor (before : Prefix dispatch fuel l rest s) :
    schedule dispatch fuel l = run dispatch fuel rest s := by
  obtain ⟨enough, pre, rows, ran⟩ := before
  rw [schedule, ite_eq_right (by omega), rows, append, M.bind_apply, ran]

theorem Prefix.step {row : LinkedUnit} (before : Prefix dispatch fuel l (row :: rest) s)
    (ran : run dispatch fuel [row] s = .ok () t) : Prefix dispatch fuel l rest t := by
  obtain ⟨enough, pre, rows, reached⟩ := before
  refine ⟨enough, pre ++ [row], by simp [rows], ?_⟩
  rw [append, M.bind_apply, reached]
  exact ran

theorem Prefix.hit {id stmt env site spare}
    (before : Prefix dispatch fuel l ((id, stmt, env) :: rest) s)
    (found : inspectStmt fuel env stmt {s with region := id + 1} = .atCall site spare t) :
    Hit dispatch fuel l ⟨id, site, spare, rest⟩ t := by
  obtain ⟨enough, pre, rows, ran⟩ := before
  exact ⟨enough, pre, stmt, env, s, rows, ran, found⟩

variable {a : Pending} {v : Val} {flow : Flow}

/-- Resume the actual frames at the budget observed by the hook.
A successful handler alone does not establish a completed declaration. -/
theorem Hit.resume (hit : Hit dispatch fuel l a s)
    (done : a.site.resume a.spare (dispatch a.spare a.site.callee .undef a.site.args) s = .ok flow t) :
    Prefix dispatch fuel l a.rest {t with region := 0} := by
  obtain ⟨enough, pre, stmt, env, prior, rows, ran, found⟩ := hit
  have before : Prefix dispatch fuel l ((a.id, stmt, env) :: a.rest) prior := ⟨enough, pre, rows, ran⟩
  apply before.step
  rw [run, M.bind_apply, inRegion_result]
  unfold exec
  rw [found, Split.run, done]
  rfl

/-- A return supplies the state in which to bind the result. The next
inspection must read from that state after the region reset. -/
theorem Hit.returned (hit : Hit dispatch fuel l a s) (enough : 3 ≤ a.spare)
    (reply : dispatch a.spare a.site.callee .undef a.site.args s = .ok v t)
    (accepted : a.site.use.accept v t = .ok flow u) :
    Prefix dispatch fuel l a.rest {u with region := 0} := by
  apply hit.resume (flow := flow)
  obtain ⟨n, eq⟩ : ∃ n, a.spare = n+3 := ⟨a.spare-3, by omega⟩
  rw [eq] at reply ⊢
  rw [CallSite.resume_eq, M.bind_apply, reply]
  exact accepted

/-- A throwing callback leaves all its writes in place. No result is
bound and no later unit runs. -/
theorem Hit.thrown (hit : Hit dispatch fuel l a s) (enough : 3 ≤ a.spare)
    (reply : dispatch a.spare a.site.callee .undef a.site.args s = .throw v t) :
    schedule dispatch fuel l = .throw v t :=
  hit.factor.trans (Pending.raised enough reply)

end EsmSplit.Approaches.Operations.MachineOuter

end
