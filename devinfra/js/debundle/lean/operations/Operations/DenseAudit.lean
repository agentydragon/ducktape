module

public import Operations.DenseDecision
public import Operations.JointPlacement
public import Operations.RecordRotationAudit
public import EsmSplit.CoreJS.LinkedRun
public import EsmSplit.CoreJS.OrderedRun
public import EsmSplit.CoreJS.ThrowEquivalent

public section

namespace EsmSplit.Approaches.Operations.DenseDecision

open CoreJS CoreJS.LinkedBehavior

variable {s t : State World.probe} {env : Env} {es : List Expr} {vs : List Val}
  {v : Val} {e : Expr} {n frames need cost : Nat} {u : LinkedUnit} {us : List LinkedUnit}

private theorem Arguments.run (args : Arguments s env es vs n frames need) (w : World) (d : Display) (fuel : Nat) :
    evalArgs fuel env es (linkState w d s) =
      if n ≤ fuel then .ok vs (linkState w d s) else .fuel := by
  induction args generalizing fuel with
  | nil => cases fuel <;> rfl
  | @text es vs n frames need x tail ih =>
    match fuel with
    | 0 => rfl
    | 1 => rw [ite_eq_right (by omega)]; rfl
    | m+2 =>
      change (evalArgs (m+1) env es >>= fun ys => pure (.str x :: ys)) (linkState w d s) = _
      rw [M.bind_apply, ih]
      simp only [Nat.max_le, Nat.succ_le_succ_iff,
        Nat.zero_le, true_and]
      by_cases h : n ≤ m+1 <;> simp only [h, ↓reduceIte] <;> rfl
  | @binding es vs n frames need x v read tail ih =>
    match fuel with
    | 0 => rfl
    | 1 => rw [ite_eq_right (by omega)]; rfl
    | m+2 =>
      change (readVar env x >>= fun head => evalArgs (m+1) env es >>= fun ys =>
        pure (head :: ys)) (linkState w d s) = _
      simp only [M.bind_apply, read, ih, Nat.max_le, Nat.succ_le_succ_iff, Nat.zero_le, true_and]
      by_cases h : n ≤ m+1 <;> simp only [h, ↓reduceIte] <;> rfl
  | @spread x c a b o es vs n frames need bound live found snapshot native tail ih =>
    have read : readVar env x (linkState w d s) = .ok (.obj a) (linkState w d s) := by
      have cell : (linkState w d s).cellAt c = some ⟨some (.obj a), b⟩ := live
      simp only [readVar, bound, M.bind_apply, getState, cell]
      rfl
    have iteration : NativeArrayIteration (linkState w d s) := by
      obtain ⟨⟨p, hp, pp, it⟩, ⟨q, hq, pq, next⟩⟩ := native
      exact ⟨⟨p, hp, pp, it⟩, ⟨q, hq, pq, next⟩⟩
    match fuel with
    | 0 => rfl
    | 1 => rw [ite_eq_right (by omega)]; rfl
    | m+2 =>
      have record : (linkState w d s).objAt a = some o := found
      change (readVar env x >>= fun v => iteratorValues (m+1) (callFn (m+1)) v >>= fun xs =>
        evalArgs (m+1) env es >>= fun ys => pure (xs ++ ys)) (linkState w d s) = _
      simp only [M.bind_apply, read, snapshot.iterate record iteration]
      by_cases h : snapshot.texts.length < m+1
      · rw [ite_eq_left h]
        simp only [ih]
        by_cases enough : n ≤ m+1
        · rw [ite_eq_left enough, ite_eq_left (by omega)]
          rfl
        · rw [ite_eq_right enough, ite_eq_right (by omega)]
      · rw [ite_eq_right h, ite_eq_right (by omega)]

private theorem Value.run (value : Value s env e v t n cost) (w : World) (d : Display) (fuel : Nat) :
    evalExpr fuel env e (linkState w d s) =
      if n ≤ fuel then .ok v (linkState w d t) else .fuel := by
  cases value with
  | text | number => cases fuel <;> rfl
  | @array es vs n frames need a t args made =>
    have allocated := wi_alloc (display := d) w (arrayObject vs) s
    rw [made, transportResult] at allocated
    cases fuel with
    | zero => rfl
    | succ m =>
      simp only [evalExpr, M.bind_apply, args.run w d m, Nat.add_le_add_iff_right]
      by_cases h : n ≤ m <;> simp only [h, ↓reduceIte, allocated] <;> rfl

private theorem Step.run (row : Step s u t n cost) (w : World) (d : Display) (fuel : Nat) :
    unitStep fuel u (linkState w d s) =
      if n ≤ fuel then .ok .normal (linkState w d t) else .fuel := by
  cases row with
  | record built =>
    simpa only [unitStep, ← Nat.not_lt, ite_not] using built.eval w d fuel
  | @declare id env x e v mid n cost c bound value =>
    cases fuel with
    | zero => rfl
    | succ m =>
      have ran := value.run w d m
      change evalExpr m env e {linkState w d s with region := id+1} = _ at ran
      simp only [unitStep, runUnit, LinkedUnit.env, LinkedUnit.id, CoreJS.inRegion,
        modifyState, M.bind_apply, execStmt, ran, Nat.add_le_add_iff_right]
      by_cases h : n ≤ m <;> simp only [h, ↓reduceIte, initVar, bound] <;> rfl
  | @discard id env es v mid n cost value =>
    cases fuel with
    | zero => rfl
    | succ m =>
      have ran := value.run w d m
      change evalExpr m env (.arr es) {linkState w d s with region := id+1} = _ at ran
      simp only [unitStep, runUnit, LinkedUnit.env, LinkedUnit.id, CoreJS.inRegion,
        modifyState, M.bind_apply, execStmt, ran, Nat.add_le_add_iff_right]
      by_cases h : n ≤ m <;> simp only [h, ↓reduceIte] <;> rfl

theorem Trace.run (rows : Trace s us t n cost) (w : World) (d : Display) (fuel : Nat) :
    runUnits fuel us (linkState w d s) =
      if n ≤ fuel then .ok () (linkState w d t) else .fuel := by
  induction rows with
  | nil => rw [ite_eq_left (Nat.zero_le fuel)]; rfl
  | @cons s u mid n cost us last m price first rest ih =>
    rw [runUnits_cons_apply, first.run w d]
    by_cases h : n ≤ fuel
    · simp only [Nat.max_le, h, true_and, ↓reduceIte]
      exact ih
    · simp only [Nat.max_le, h, false_and, ↓reduceIte]

theorem Checked.holds {ps p q} (checked : Checked ps p q) :
    Strength.allOutcomes.Holds (HostPromise.Worlds ps) p q := by
  cases checked with
  | mk work _ saved left right =>
    have runs := saved.extendRuns (by
      intro w _ d fuel
      rw [left.run, right.run])
    intro w _ d fuel
    refine work.pair.run_of_active saved.prefixLift.schedule.ready saved.prefixLift.schedule.root
      saved.boundary.empty w d runUnits ?_ HoistedFunctionLink.runUnits_filter_inert fuel ?_
    · intro units s
      cases units with
      | nil => rfl
      | cons u us => obtain ⟨id, stmt, env⟩ := u; rfl
    · intro n
      have ran := runs w trivial d (n+1)
      rw [← work.rows.before.active_eq, ← work.rows.after.active_eq] at ran
      exact ran

end EsmSplit.Approaches.Operations.DenseDecision

end
