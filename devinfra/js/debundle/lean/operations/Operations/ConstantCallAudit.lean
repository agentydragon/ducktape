module

public import Operations.NullaryWriterAudit
public import Operations.NumericCallAudit
public import Operations.ConstantCallPlacement
public import Operations.LexicalExchange
public import Operations.StableProjectionAudit

public section

namespace EsmSplit.Approaches.Operations.ConstantCallPlacement

open CoreJS CoreJS.LinkedBehavior
open SharedPrefix (Callee)

/-- Once the evaluator has reached the literal RHS, PutValue writes the
same live cell as the machine assignment. -/
private theorem assignEval {s : State w} {env : Env} {x : Name} {dest : Addr} {old v : Val} {rhs : Expr}
    (bound : env.vars.lookup x = some dest) (live : s.cellAt dest = some ⟨some old, true⟩)
    (lit : rhs.literalValue? = some v) (k : Nat) :
    execStmt (k+3) env (.expr (.assign (.var x) rhs)) s = .ok .normal (s.assign dest v) := by
  cases rhs <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit <;>
    subst lit <;> simp only [execStmt, evalExpr, evalTarget, pure_bind, putRef, M.bind_apply,
      SharedPrefix.writeLive bound live] <;> rfl

private theorem Write.step {s u next} (write : Write s u next) :
    ∃ cost : Nat, ∀ w d n, unitStep n u (linkState w d s) =
      if n < cost then .fuel else .ok .normal (linkState w d next) := by
  cases write with
  | lexical lex r value => exact ⟨2, LexicalExchange.postWrite r lex value⟩
  | @varLiteral id env x rhs dest old v bound live lit =>
    refine ⟨2, ?_⟩
    intro w d n
    match n with
    | 0 | 1 => rfl
    | k+2 =>
      have active : ({linkState w d s with region := id+1}).cellAt dest = some ⟨some old, true⟩ := live
      simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion, execStmt,
        evalExpr_literalValue lit, pure_bind, modifyState, M.bind_apply, SharedPrefix.writeLive bound active,
        show ¬k+2 < 2 by omega, ↓reduceIte]
      rfl
  | @assign id env x rhs dest old v bound live lit =>
    refine ⟨3, ?_⟩
    intro w d n
    match n with
    | 0 | 1 | 2 => rfl
    | k+3 =>
      rw [ite_eq_right (show ¬k+3 < 3 by omega)]
      change inRegion id (execStmt (k+3) env (.expr (.assign (.var x) rhs))) _ = _
      rw [inRegion_result, assignEval (s := {linkState w d s with region := id+1}) bound live lit] <;> rfl

/-- The evaluator spends three levels entering the closure and its return
statement. Its expression depth is independent of the machine transition count. -/
private theorem evalCall {ready : State World.probe} {env f} (c : Callee ready env f) {s : State w}
    (obj : s.objAt c.fn = some c.obj) (n : Nat) :
    callFn (n+1) (.obj c.fn) .undef [] s =
      match n with
      | 0 | 1 => .fuel
      | k+2 => evalExpr k {c.closed with this := .undef} c.body s := by
  rw [callFn_local obj c.plain c.code rfl rfl]
  change (enterFunction (.mk c.name .normal c.self [] [.ret c.body] c.site) c.closed .undef [] >>= fun inner =>
    execStmts n inner [.ret c.body] >>= Flow.functionResult) s = _
  rw [SharedPrefix.pureEntry c.closed c.argsFree c.targetFree, pure_bind]
  match n with
  | 0 | 1 => rfl
  | k+2 =>
    simp only [execStmts, continueBody, CoreJS.execStmt, map_eq_pure_bind, M.bind_apply]
    cases evalExpr k {c.closed with this := .undef} c.body s <;> rfl

private def Held {ready : State World.probe} {env f} (c : Callee ready env f) (t : State w) : Prop :=
  MachineProjection.Preserves ready (c.src :: c.summary.cells) t ∧ t.objAt c.fn = some c.obj

private theorem callRow {ready : State World.probe} {env f dst x} (c : Callee ready env f) (target : env.vars.lookup x = some dst)
    (i fuel : Nat) :
    let u : LinkedUnit := (i, .decl .const x (.call (.var f) []), env)
    (∀ t : State w, Held c t → unitStep fuel u t = .fuel) ∨
    (∀ t : State w, Held c t → unitStep fuel u t = .ok .normal {t.assign dst c.summary.value with region := 0}) := by
  intro u
  match fuel with
  | 0 | 1 | 2 => exact .inl fun _ _ => rfl
  | n+3 =>
    have run (t : State w) (held : Held c t) := evalCall c (s := {t with region := i+1}) held.2 n
    have read (t : State w) (held : Held c t) :
        readVar env f {t with region := i+1} = .ok (.obj c.fn) {t with region := i+1} := by
      simp only [readVar, c.linked, M.bind_apply, getState,
        show ({t with region := i+1}).cellAt c.src = _ from (held.1 _ List.mem_cons_self).trans c.cell]
      rfl
    match n with
    | 0 | 1 =>
      left; intro t h
      simp only [u, unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion, CoreJS.execStmt, evalExpr,
        directExprCall, evalArgs, M.bind_apply, modifyState, read t h, pure_bind, run t h] <;> rfl
    | k+2 =>
      rcases StableRead.derivationRead c.summary.derivation (w := w) (by simp [StableIntrinsic.Worlds]) k with low | ok
      · left; intro t h
        have stop := low {t with region := i+1} (fun a mem => h.1 a (List.mem_cons_of_mem _ mem))
        simp only [u, unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion, CoreJS.execStmt, evalExpr,
          directExprCall, evalArgs, M.bind_apply, modifyState, read t h, pure_bind, run t h, stop] <;> rfl
      · right; intro t h
        have done := ok {t with region := i+1} (fun a mem => h.1 a (List.mem_cons_of_mem _ mem))
        simp only [u, unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion, CoreJS.execStmt, evalExpr,
          directExprCall, evalArgs, M.bind_apply, modifyState, read t h, pure_bind, run t h, done, initVar, target] <;> rfl

private theorem Replayed.eval {s u t m e} (h : Replayed s u t m e) (w : World) (d : Display) (fuel : Nat) :
    unitStep fuel u (linkState w d s) = if fuel < e then .fuel else .ok .normal (linkState w d t) := by
  cases h with
  | @marker id env x rhs dest v bound lit =>
    match fuel with
    | 0 | 1 => rfl
    | k+2 =>
      simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion, execStmt,
        evalExpr_literalValue lit, pure_bind, modifyState, M.bind_apply, initVar, bound,
        show ¬k+2 < 2 by omega, ↓reduceIte]
      rfl
  | @writer id env f x src fn mutable dest linked live target call =>
    let active := {linkState w d s with region := id+1}
    have read : readVar env f active = .ok fn active := by
      have cell : active.cellAt src = _ := live
      simp only [readVar, linked, M.bind_apply, getState, cell]
      rfl
    dsimp only [active] at read
    match fuel with
    | 0 | 1 | 2 => rw [ite_eq_left (by omega)]; rfl
    | k+3 =>
      have args : (evalArgs (k+1) env [] : M w _) = pure [] := rfl
      have run : callFn (k+1) fn .undef [] {linkState w d s with region := id+1} = _ := call.eval w d (k+1)
      simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion, execStmt, evalExpr,
        directExprCall, args, M.bind_apply, modifyState, read, pure_bind, run]
      by_cases low : k+1 < call.evalCost
      · simp only [low, ite_eq_left (show k+3 < max 3 (call.evalCost+2) by omega), ↓reduceIte]
      · simp only [low, ite_eq_right (show ¬k+3 < max 3 (call.evalCost+2) by omega), ↓reduceIte, initVar, target]; rfl
  | @numeric id env f x arg src fn mutable dest linked live target call =>
    let active := {linkState w d s with region := id+1}
    have read : readVar env f active = .ok fn active := by
      have cell : active.cellAt src = _ := live
      simp only [readVar, linked, M.bind_apply, getState, cell]
      rfl
    dsimp only [active] at read
    match fuel with
    | 0 | 1 | 2 => rw [ite_eq_left (by omega)]; rfl
    | 3 =>
      rw [ite_eq_left (by omega)]
      simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion, execStmt, evalExpr,
        directExprCall, evalArgs, M.bind_apply, modifyState, read, pure_bind]
      rfl
    | k+4 =>
      have args : (evalArgs (k+2) env [.num arg] : M w _) = pure [.num arg] := rfl
      have run : callFn (k+2) fn .undef [.num arg] {linkState w d s with region := id+1} = _ := call.eval w d (k+2)
      simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion, execStmt, evalExpr,
        directExprCall, args, M.bind_apply, modifyState, read, pure_bind, run]
      by_cases low : k+2 < call.evalCost
      · simp only [low, ite_eq_left (show k+4 < max 4 (call.evalCost+2) by omega), ↓reduceIte]
      · simp only [low, ite_eq_right (show ¬k+4 < max 4 (call.evalCost+2) by omega), ↓reduceIte, initVar, target]; rfl

/-- Interpret the saved resolved call, writes and orientation at the evaluator's own fuel. -/
theorem Exchange.runs {s us vs} (exchange : Exchange s us vs) : ∀ w d n,
    runUnits n us (linkState w d s) = runUnits n vs (linkState w d s) := by
  induction exchange with
  | @call s i j env other f x y rhs kind dst c target peer sep =>
    intro w d n
    refine StableRead.swapWith peer (w := w) (by simp [HostPromise.Worlds]) j d n
      sep.2.2.1 sep.2.2.2 (callRow c target i n) ⟨fun _ _ => rfl, c.found⟩ ?_
    exact ⟨fun a mem => (linkState w d s).cellAt_assign_other _ _ a fun h => sep.2.1 (h ▸ mem), c.found⟩
  | @calls ready i j env other f g x y dst mark a ax b by_ sep =>
    intro w d n
    let s := linkState w d ready
    have startA : Held a s := ⟨fun _ _ => rfl, a.found⟩
    have startB : Held b s := ⟨fun _ _ => rfl, b.found⟩
    have keptA : Held a {s.assign mark b.summary.value with region := 0} :=
      ⟨fun c mem => s.cellAt_assign_other _ _ c fun h => sep.2.1 (h ▸ mem), a.found⟩
    have keptB : Held b {s.assign dst a.summary.value with region := 0} :=
      ⟨fun c mem => s.cellAt_assign_other _ _ c fun h => sep.2.2 (h ▸ mem), b.found⟩
    change runUnits n _ s = runUnits n _ s
    rcases callRow (w := w) a ax i n with miss | done <;> rcases callRow (w := w) b by_ j n with low | ok
    · simp only [runUnits_cons_apply, miss s startA, low s startB]
    · simp only [runUnits_cons_apply, miss s startA, ok s startB, miss _ keptA]
    · simp only [runUnits_cons_apply, done s startA, low s startB, low _ keptB]
    · simp only [runUnits_cons_apply, done s startA, ok s startB, ok _ keptB, done _ keptA]
      simpa only [State.assign] using congrArg (fun t : State w => runUnits n [] {t with region := 0})
        (s.assign_comm dst mark a.summary.value b.summary.value sep.1)
  | replay h =>
    intro w d n
    cases h with
    | mk first second other last mc ec =>
      rw [runUnits_atCost_pair (first.eval w d n) (second.eval w d n),
        runUnits_atCost_pair (other.eval w d n) (last.eval w d n), ec]
  | reverse step ih => exact fun w d n => (ih w d n).symm
  | @prepend s u next us vs write rest ih =>
    obtain ⟨cost, step⟩ := write.step
    intro w d n
    rw [runUnits_cons_apply n u us, runUnits_cons_apply n u vs, step]
    by_cases low : n < cost <;> simp only [low, ↓reduceIte] <;> first | rfl | exact ih w d n
  | ordered step rows ih =>
    exact fun w d n => (ih w d n).trans (congrFun (runUnits_same n rows.same) _)

end EsmSplit.Approaches.Operations.ConstantCallPlacement

end
