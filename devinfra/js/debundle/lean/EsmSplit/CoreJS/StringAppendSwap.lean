module

public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.StringAppendPrefix

public section

namespace CoreJS.StringAppendSwap

open LinkedBehavior

variable {w : World} {c : Addr} {v : Option Val}

/-- A local initializer can capture the cell, but a successful step
replaces only its own region. -/
private theorem keep {u : LinkedUnit} (ok : localPivotOk u = true)
    (away : c.region ≠ u.id + 1) {s t : State w} {n : Nat} {f : Flow}
    (before : Has s c v) (ran : runUnit n u.env u.id u.stmt s = .ok f t) : Has t c v := by
  obtain ⟨mid, done, rfl⟩ := runUnit_ok ran
  obtain ⟨h, cells, rfl, _⟩ := localPivotOk_sound ok n _ _ _ _ (Sees.refl rfl) done
  change (State.put {s with region := u.id + 1} (u.id + 1) h cells).cellAt c = _
  simp only [State.cellAt_put, away, ↓reduceIte]
  exact before

private theorem initialized {env : Env} {x : Name} {k : DeclKind} {a : JSString}
    (linked : env.vars.lookup x = some c) {s t : State w} {n id : Nat} {f : Flow}
    (before : Has s c v) (ran : runUnit n env id (.decl k x (.str a)) s = .ok f t) :
    Has t c (some (.str a)) := by
  match n with
  | 0 | 1 => cases k <;> contradiction
  | n + 2 =>
    have assigned : t = {s.assign c (.str a) with region := 0} := by
      have active : ({s with region := id + 1} : State w).cellAt c = some ⟨v, true⟩ := before
      cases k <;> cases v <;>
        simp only [runUnit, inRegion_result, execStmt, evalExpr, pure_bind, initVar, writeVar,
          linked, M.bind_apply, getState, active] at ran <;> cases ran <;> rfl
    rw [assigned]
    change (s.assign c (.str a)).cellAt c = _
    rw [State.cellAt_assign_self, show s.cellAt c = _ from before]
    rfl

private def appendUnit (id : Nat) (env : Env) (x : Name) (b : String) : LinkedUnit :=
  (id, .expr (.assignOp (.var x) .add (.str (.text b))), env)

private def projected (owner : Nat) (env : Env) (x : Name) (a b : String) : LinkedUnit :=
  (owner, .decl .const x (.seq .undef (.str (.text (a ++ b)))), env)

/-- A resolved compound assignment adds the two primitive strings and
writes the result back to the same cell. -/
theorem appendValue {env : Env} {x : Name} {a : String} {s : State w}
    (linked : env.vars.lookup x = some c) (known : Has s c (some (.str (.text a))))
    (b : String) (n : Nat) :
    evalExpr (n + 2) env (.assignOp (.var x) .add (.str (.text b))) s =
      .ok (.str (.text (a ++ b))) (s.assign c (.str (.text (a ++ b)))) := by
  have read : readVar env x s = .ok (.str (.text a)) s := by
    simp only [readVar, linked, M.bind_apply, getState, show s.cellAt c = _ from known]
    rfl
  let value := Val.str (.text (a ++ b))
  have write : writeVar env x value s = .ok () (s.assign c value) := by
    simp only [writeVar, linked, M.bind_apply, getState, show s.cellAt c = _ from known]
    rfl
  simp only [evalExpr, evalTarget, pure_bind, getRef, putRef, M.bind_apply]
  simp only [pure, read]
  change (writeVar env x value >>= fun _ => pure value) s = _
  rw [M.bind_apply, write]
  rfl

/-- A string append has the same depth and single cell write as a
padded initializer. Neither step allocates, so its region is immaterial. -/
private theorem project {env : Env} {x : Name} {a : String} {s : State w}
    (linked : env.vars.lookup x = some c) (known : Has s c (some (.str (.text a))))
    (b : String) (id owner n : Nat) :
    let u := appendUnit id env x b
    let v := projected owner env x a b
    runUnit n u.env u.id u.stmt s = runUnit n v.env v.id v.stmt s := by
  dsimp only
  match n with
  | 0 | 1 | 2 => rfl
  | n + 3 =>
    have append := appendValue (s := {s with region := id + 1}) linked known b n
    simp only [appendUnit, projected, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt,
      runUnit, inRegion_result, execStmt, initVar, linked, M.bind_apply, append]
    rfl

abbrev EqualRuns (ready : State World.probe) (us vs : List LinkedUnit) :=
  ∀ w display n, runUnits n us (linkState w display ready) = runUnits n vs (linkState w display ready)

/-- Project only within the proof of this adjacent exchange. The real
prefix still runs, and either order restores the original append. -/
private theorem restore {ready : State World.probe} {pre : List LinkedUnit}
    {env : Env} {x : Name} {a b : String} {id owner : Nat} {pivot : LinkedUnit}
    (linked : env.vars.lookup x = some c)
    {old : Option Val} (initial : Has ready c old)
    (tracked : Prefix localPivotOk c old pre (some (.str (.text a))))
    (ok : localPivotOk pivot = true) (away : c.region ≠ pivot.id + 1)
    (swap : EqualRuns ready (pre ++ [projected owner env x a b, pivot])
      (pre ++ [pivot, projected owner env x a b])) :
    EqualRuns ready (pre ++ [appendUnit id env x b, pivot]) (pre ++ [pivot, appendUnit id env x b]) := by
  intro w display n
  have cons (u : LinkedUnit) (us : List LinkedUnit) :
      runUnits (W := w) n (u :: us) = (runUnit n u.env u.id u.stmt >>= fun _ => runUnits n us) := rfl
  have replace {left right : List LinkedUnit}
      (same : ∀ s : State w, Has s c (some (.str (.text a))) →
        runUnits n left s = runUnits n right s) :=
    tracked.congr (runUnits n) (fun u => runUnit n u.env u.id u.stmt) cons
      (fun h d v ran => keep h d v ran) (fun h v ran => initialized h v ran) same
      (s := linkState w display ready) initial
  refine Eq.trans (replace ?_) ((swap w display n).trans (replace ?_))
  · intro s live
    simp only [cons, M.bind_apply, project linked live b id owner n]
  · intro s live
    simp only [cons, M.bind_apply]
    cases ran : runUnit n pivot.env pivot.id pivot.stmt s with
    | ok f t => simp only [project linked (keep ok away live ran) b id owner n]
    | _ => rfl

/-- Only the checked prefix may establish the string value. The callback
must prove the exact swap of the projected unit at that same prefix. -/
def check? (ready : State World.probe) (pre : List LinkedUnit)
    (localSwap : ∀ u v : LinkedUnit, Option (PLift (EqualRuns ready (pre ++ [u, v]) (pre ++ [v, u])))) :
    (u v : LinkedUnit) → Option (PLift (EqualRuns ready (pre ++ [u, v]) (pre ++ [v, u])))
  | (_, .expr (.assignOp (.var x) .add (.str (.text b))), env), pivot => do
    guard (pivot.stmt matches .decl _ _ (.func _))
    match linked : env.vars.lookup x with
    | none => none
    | some c =>
      if ok : localPivotOk pivot = true ∧ c.region ≠ pivot.id + 1 then
        match initial : ready.cellAt c with
        | some ⟨old, true⟩ =>
          let ⟨some (.str (.text a)), ⟨tracked⟩⟩ ← track localPivotOk c old pre | none
          let ⟨swap⟩ ← localSwap (projected (c.region - 1) env x a b) pivot
          return ⟨restore linked initial tracked ok.1 ok.2 swap⟩
        | _ => none
      else none
  | _, _ => none

end CoreJS.StringAppendSwap
