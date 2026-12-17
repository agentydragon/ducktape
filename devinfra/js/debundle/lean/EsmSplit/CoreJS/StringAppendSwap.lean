module

public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.Schedule

public section

namespace CoreJS.StringAppendSwap

open LinkedBehavior

variable {w : World} {c : Addr} {v : Option Val}

private def Has (s : State w) (c : Addr) (v : Option Val) :=
  s.cellAt c = some ⟨v, true⟩

/-- A local initializer can capture the cell, but a successful step
replaces only its own region. -/
private theorem keep {u : LinkedUnit} (ok : localPivotOk u = true)
    (away : c.region ≠ u.id + 1) {s t : State w} {n : Nat} {f : Flow}
    (before : Has s c v) (ran : unitStep n u s = .ok f t) : Has t c v := by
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

private def track (c : Addr) (v : Option Val) : (pre : List LinkedUnit) →
    Option (Σ value : Option Val, PLift (∀ {w : World} {s t : State w} {n : Nat},
      Has s c v → runUnits n pre s = .ok () t → Has t c value))
  | [] => some ⟨v, ⟨by intro _ _ _ _ h run; cases run; exact h⟩⟩
  | u :: us => do
    if ok : localPivotOk u = true ∧ c.region ≠ u.id + 1 then
      let ⟨value, ⟨tail⟩⟩ ← track c v us
      return ⟨value, ⟨by
        intro _ _ _ _ before run
        obtain ⟨_, _, step, rest⟩ := bind_ok run
        exact tail (keep ok.1 ok.2 before step) rest⟩⟩
    else
      match hu : u with
      | (_, .decl _ x (.str a), env) =>
        if linked : env.vars.lookup x = some c then
          let ⟨value, ⟨tail⟩⟩ ← track c (some (.str a)) us
          return ⟨value, ⟨by
            subst u
            intro _ _ _ _ before run
            obtain ⟨_, _, step, rest⟩ := bind_ok run
            exact tail (initialized linked before step) rest⟩⟩
        else none
      | _ => none

private def appendUnit (id : Nat) (env : Env) (x : Name) (b : String) : LinkedUnit :=
  (id, .expr (.assignOp (.var x) .add (.str (.text b))), env)

private def projected (owner : Nat) (env : Env) (x : Name) (a b : String) : LinkedUnit :=
  (owner, .decl .const x (.seq .undef (.str (.text (a ++ b)))), env)

/-- A string append has the same depth and single cell write as a
padded initializer. Neither step allocates, so its region is immaterial. -/
private theorem project {env : Env} {x : Name} {a : String} {s : State w}
    (linked : env.vars.lookup x = some c) (known : Has s c (some (.str (.text a))))
    (b : String) (id owner n : Nat) :
    unitStep n (appendUnit id env x b) s = unitStep n (projected owner env x a b) s := by
  match n with
  | 0 | 1 | 2 => rfl
  | n + 3 =>
    have active : ({s with region := id + 1} : State w).cellAt c =
        some ⟨some (.str (.text a)), true⟩ := known
    let t : State w := {s with region := id + 1}
    have read : readVar env x t = .ok (.str (.text a)) t := by
      simp only [readVar, linked, M.bind_apply, getState, show t.cellAt c = _ from active]
      rfl
    have write (value : Val) : writeVar env x value t = .ok () (t.assign c value) := by
      simp only [writeVar, linked, M.bind_apply, getState, show t.cellAt c = _ from active]
      rfl
    let value := Val.str (.text (a ++ b))
    have append : evalExpr (n + 2) env (.assignOp (.var x) .add (.str (.text b))) t =
        .ok value (t.assign c value) := by
      simp only [evalExpr, evalTarget, pure_bind, getRef, putRef, M.bind_apply]
      simp only [pure, read]
      -- Addition of two primitive strings reduces directly to their concatenation.
      change (writeVar env x value >>= fun _ => pure value) t = _
      rw [M.bind_apply, write]
      rfl
    dsimp only [t] at append
    simp only [unitStep, appendUnit, projected, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt,
      runUnit, inRegion_result, execStmt, initVar, linked, M.bind_apply, append]
    rfl

abbrev EqualRuns (ready : State World.probe) (us vs : List LinkedUnit) :=
  ∀ w display n, runUnits n us (linkState w display ready) = runUnits n vs (linkState w display ready)

/-- Project only within the proof of this adjacent exchange. The real
prefix still runs, and either order restores the original append. -/
private theorem restore {ready : State World.probe} {pre : List LinkedUnit}
    {env : Env} {x : Name} {a b : String} {id owner : Nat} {pivot : LinkedUnit}
    (linked : env.vars.lookup x = some c)
    (known : ∀ (w : World) display n (s : State w),
      runUnits n pre (linkState w display ready) = .ok () s → Has s c (some (.str (.text a))))
    (ok : localPivotOk pivot = true) (away : c.region ≠ pivot.id + 1)
    (swap : EqualRuns ready (pre ++ [projected owner env x a b, pivot])
      (pre ++ [pivot, projected owner env x a b])) :
    EqualRuns ready (pre ++ [appendUnit id env x b, pivot]) (pre ++ [pivot, appendUnit id env x b]) := by
  intro w display n
  have eq := swap w display n
  simp only [runUnits_append, M.bind_apply] at eq ⊢
  cases run : runUnits n pre (linkState w display ready) with
  | ok _ s =>
    rw [run] at eq
    have initial := known w display n s run
    simp only [runUnits_cons_apply, project linked initial b id owner n] at eq ⊢
    cases step : unitStep n pivot s with
    | ok f t =>
      rw [step] at eq
      simp only [project linked (keep ok away initial step) b id owner n]
      exact eq
    | _ => rw [step] at eq; exact eq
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
          let ⟨some (.str (.text a)), ⟨known⟩⟩ ← track c old pre | none
          let ⟨swap⟩ ← localSwap (projected (c.region - 1) env x a b) pivot
          return ⟨restore linked (fun w d _ _ run =>
            known (s := linkState w d ready) initial run) ok.1 ok.2 swap⟩
        | _ => none
      else none
  | _, _ => none

end CoreJS.StringAppendSwap
