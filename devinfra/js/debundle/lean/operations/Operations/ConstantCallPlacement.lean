module

public import Operations.JointPlacement
public import Operations.LexicalExchange
public import EsmSplit.CoreJS.ConstantCallSwap

public section

namespace EsmSplit.Approaches.Operations.ConstantCallPlacement

open CoreJS CoreJS.LinkedBehavior

/-- Two executions of the same linked prefix, with each interpreter's own
fuel accounting. The call target is inspected once for both proofs. -/
structure Runs (ready : State World.probe) (us vs : List LinkedUnit) : Prop where
  eval : ∀ w d fuel, runUnits fuel us (linkState w d ready) = runUnits fuel vs (linkState w d ready)
  machine : ∀ w d n, Machine.runUnits (n+2) us (linkState w d ready) =
    Machine.runUnits (n+2) vs (linkState w d ready)

private def direct? (ready : State World.probe) : (a b : LinkedUnit) → Option (PLift (Runs ready [a,b] [b,a]))
  | (i, .decl .const x (.call (.var f) []), env), (j, .decl .const y (.str marker), other) => do
    let ⟨src, source⟩ ← (env.vars.lookup f).attach
    let ⟨dst, target⟩ ← (env.vars.lookup x).attach
    let ⟨mark, peer⟩ ← (other.vars.lookup y).attach
    let .isTrue sep := (inferInstance : Decidable (src ≠ dst ∧ src ≠ mark ∧ dst ≠ mark)) | none
    match cell : ready.cellAt src with
    | some ⟨some (.obj fn), writable⟩ =>
      match found : ready.objAt fn with
      | some o =>
        match plain : o.proxy, code : o.code with
        | none, some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed []) =>
          return ⟨⟨fun w d n =>
            (ConstantCallSwap.independent (w := w) (id := i) (j := j) (marker := marker)
              (fn := fn) (writable := writable) source target peer plain code sep n).swap []
                (linkState w d ready) ⟨cell, found⟩, by
            intro w d n
            let s := linkState w d ready
            let call := inRegion i (Machine.execStmt (n+2) env (.decl .const x (.call (.var f) [])) : M w Flow)
            let label := inRegion j (Machine.execStmt (n+2) other (.decl .const y (.str marker)) : M w Flow)
            have left (t : State w) (live : t.cellAt src = ready.cellAt src) (heap : t.objAt fn = some o) :
                call t = if n+2 < 13 then .fuel else .ok .normal {t.assign dst (.num value) with region := 0} := by
              have run := SharedPrefix.constantBudget (s := {t with region := i+1})
                source (live.trans cell) heap plain code x (n+2)
              simp only [call, CoreJS.inRegion, modifyState, M.bind_apply, run, initVar, target]
              by_cases low : n+2 < 13 <;> simp only [low, ↓reduceIte] <;> rfl
            have right (t : State w) :
                label t = if n < 2 then .fuel else .ok .normal {t.assign mark (.str marker) with region := 0} :=
              SharedPrefix.literalWrite (s := t) (by decide) peer (by rfl) n
            change (call >>= fun _ => label >>= fun _ => pure ()) s =
              (label >>= fun _ => call >>= fun _ => pure ()) s
            have keep : ({s.assign mark (.str marker) with region := 0} : State w).cellAt src = ready.cellAt src :=
              s.cellAt_assign_other mark _ src sep.2.1
            have first := left s rfl found
            have after := left _ keep
              (show ({s.assign mark (.str marker) with region := 0} : State w).objAt fn = some o from found)
            by_cases low : n+2 < 13
            · by_cases short : n < 2 <;>
                simp only [M.bind_apply, first, right, after, low, short, ↓reduceIte]
            · have enough : ¬n < 2 := by omega
              simp only [M.bind_apply, first, right, after, low, enough, ↓reduceIte]
              have same := congrArg (fun t : State w => Res.ok () {t with region := 0})
                (s.assign_comm dst mark (.num value) (.str marker) sep.2.2)
              exact same⟩⟩
        | _, _ => none
      | none => none
    | _ => none
  | _, _ => none

private def pair? (s : State World.probe) (a b : LinkedUnit) : Option (PLift (Runs s [a,b] [b,a])) :=
  direct? s a b <|> (direct? s b a).map fun ⟨r⟩ =>
    ⟨⟨fun w d n => (r.eval w d n).symm, fun w d n => (r.machine w d n).symm⟩⟩

/-- The same realized store after an unchanged row, with separate
fuel thresholds for recursive evaluation and machine execution. -/
private structure Row (s : State World.probe) (u : LinkedUnit) where
  budget : MachineDeclaration.Budget s u
  cost : Nat
  eval : ∀ w d n, unitStep n u (linkState w d s) =
    if n < cost then .fuel else .ok .normal (linkState w d budget.next)

/-- Once the evaluator has reached the literal RHS, PutValue writes the
same live cell as the machine assignment. -/
private theorem assignEval {s : State w} {env : Env} {x : Name} {dest : Addr} {old v : Val} {rhs : Expr}
    (bound : env.vars.lookup x = some dest) (live : s.cellAt dest = some ⟨some old, true⟩)
    (lit : rhs.literalValue? = some v) (k : Nat) :
    execStmt (k+3) env (.expr (.assign (.var x) rhs)) s = .ok .normal (s.assign dest v) := by
  cases rhs <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit <;>
    subst lit <;> simp only [execStmt, evalExpr, evalTarget, pure_bind, putRef, M.bind_apply,
      SharedPrefix.writeLive bound live] <;> rfl

private def row? (s : State World.probe) : (u : LinkedUnit) → Option (Row s u)
  | (id, .decl kind x e, env) => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let r ← SharedPrefix.resolve? env x e
    let ⟨budget, written⟩ ← MachineDeclaration.lexicalBudget? s id lex r
    return ⟨budget, 2, by
      intro w d n
      obtain ⟨v, value, next⟩ := written.2
      rw [next]
      exact LexicalExchange.postWrite (id := id) r lex value w d n⟩
  | (id, .expr (.assign (.var x) rhs), env) => do
    let ⟨dest, bound⟩ ← (env.vars.lookup x).attach
    let ⟨v, lit⟩ ← rhs.literalValue?.attach
    match live : s.cellAt dest with
    | some ⟨some old, true⟩ =>
      let next : State World.probe := {s.assign dest v with region := 0}
      return ⟨⟨8, next, by
        intro fuel w _ d
        change inRegion id (Machine.execStmt fuel env (.expr (.assign (.var x) rhs))) _ = _
        rw [inRegion_result, SharedPrefix.assignBudget (s := {linkState w d s with region := id+1}) bound live lit]
        by_cases low : fuel < 8 <;> simp only [low, ↓reduceIte] <;> rfl⟩, 3, by
        intro w d n
        match n with
        | 0 | 1 | 2 => rfl
        | k+3 =>
          rw [ite_eq_right (show ¬k+3 < 3 by omega)]
          change inRegion id (execStmt (k+3) env (.expr (.assign (.var x) rhs))) _ = _
          rw [inRegion_result, assignEval (s := {linkState w d s with region := id+1}) bound live lit]
          rfl⟩
    | _ => none
  | _ => none

private theorem Row.prepend {s : State World.probe} {u : LinkedUnit} {us vs : List LinkedUnit}
    (r : Row s u) (rest : Runs r.budget.next us vs) : Runs s (u :: us) (u :: vs) := by
  refine ⟨?_, ?_⟩
  · intro w d n
    rw [runUnits_cons_apply n u us, runUnits_cons_apply n u vs, r.eval]
    by_cases low : n < r.cost <;> simp only [low, ↓reduceIte] <;> first | rfl | exact rest.eval w d n
  · intro w d n
    obtain ⟨id, stmt, env⟩ := u
    have ran := r.budget.run (n+2) w trivial d
    simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt] at ran
    simp only [Machine.runUnits, M.bind_apply, ran]
    by_cases low : n+2 < r.budget.threshold <;> simp only [low, ↓reduceIte] <;>
      first | rfl | exact rest.machine w d n

/-- Only the last two rows of the displaced prefix may exchange. Pass the
store actually established by each preceding row to the callee check. -/
private def saved? (s : State World.probe) : (us : List LinkedUnit) →
    Option ((out : List LinkedUnit) × PLift (Runs s us out))
  | [a,b] => do
    return ⟨[b,a], ← pair? s a b⟩
  | row :: a :: b :: tail => do
    let r ← row? s row
    let ⟨out, ⟨rest⟩⟩ ← saved? r.budget.next (a :: b :: tail)
    return ⟨row :: out, ⟨r.prepend rest⟩⟩
  | _ => none

private def exchanged? (s : State World.probe) (us vs : List LinkedUnit) : Option (PLift (Runs s us vs)) := do
  -- Most moves contain no local call: do not resolve their prefix bindings.
  guard (us.any fun u => u.stmt matches .decl .const _ (.call (.var _) []))
  let ⟨out, ⟨step⟩⟩ ← saved? s us
  let ⟨ordered⟩ ← (MachineExchange.checkOrdered out vs).toOption
  return ⟨⟨fun w d n => (step.eval w d n).trans (congrFun (runUnits_same n ordered.same) _),
    fun w d n => (step.machine w d n).trans (congrFun (ordered.runs w n) _)⟩⟩

/-- Only the call and its marker may move after the checked prefix. The checked suffix covers
every remaining row, including scope changes and abrupt completions. -/
def check? (work : MachineFamily.Prepared p q) (saved : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (MachineFamily.Checked p q × PLift (∀ w d fuel,
      runUnits fuel work.rows.before.units (linkState w d work.pair.before.ready) =
        runUnits fuel work.rows.after.units (linkState w d work.pair.before.ready))) := do
  let us := work.rows.before.units
  let vs := work.rows.after.units
  let ⟨swapped⟩ ← exchanged? work.pair.before.ready (us.take work.count) (vs.take work.count)
  let ⟨⟨checked, ran⟩⟩ ← JointPlacement.finishFor (fun _ => True) work saved
    (fun w _ => swapped.eval w) (fun w _ => swapped.machine w)
  return (⟨checked.sameExports, fun w => checked.before w trivial⟩, ⟨fun w => ran w trivial⟩)

end EsmSplit.Approaches.Operations.ConstantCallPlacement

end
