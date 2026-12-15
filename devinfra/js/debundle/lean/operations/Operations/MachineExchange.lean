module

public import Operations.OrderedMachine
public import EsmSplit.CoreJS.CellFootprint
public import EsmSplit.CoreJS.ExactProjectedSwap
public import EsmSplit.CoreJS.LinkedPivotCheck

public section

namespace EsmSplit.Approaches.Operations.MachineExchange

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

variable {w : World}

theorem append (fuel : Nat) (pre tail : List LinkedUnit) :
    (Machine.runUnits true fuel (pre ++ tail) : M w Unit) =
      (Machine.runUnits true fuel pre >>= fun _ => Machine.runUnits true fuel tail) := by
  induction pre with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    simp only [List.cons_append, Machine.runUnits, ih, bind_assoc]

/-- The unit always initializes a single cell. In particular, it cannot
invoke code, enqueue a job or inspect an earlier suspended activation. -/
structure Write (u : LinkedUnit) where
  cell : Addr
  value : Val
  step : ∀ (w : World) n (s : State w),
    CoreJS.inRegion u.id (Machine.execStmt true (n+8) u.env u.stmt) s =
      .ok .normal {s.assign cell value with region := 0}

private def write? : (u : LinkedUnit) → Option (Write u)
  | (id, .decl kind x e, env) => do
    if lexical : kind ≠ .var then
      match lit : e.literalValue?, dest : env.vars.lookup x with
      | some v, some a =>
        return ⟨a, v, by
          intro w n s
          simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env, OrderedMachine.literal lit]
          cases kind with
          | var => contradiction
          | let_ | «const» =>
            change inRegion id ((Next.over [] <$> guarded (do initVar env x v; give (.flow .normal))) >>=
              Machine.run true (n+5) >>= Ret.flow?) s = _
            simp only [initVar, dest]
            rfl⟩
      | _, _ => none
    else none
  | _ => none

/-- A declaration that copies one already initialized lexical cell into
another. Its step is conditional on the source cell being live at the
reached state; unlike `Write`, it is not a total operation on arbitrary
machine states. -/
private structure AliasRead (u : LinkedUnit) where
  cell : Addr
  source : Addr
  step : ∀ (w : World) n (s : State w) v,
    (s.cellAt source).bind Binding.value = some v →
    inRegion u.id (Machine.execStmt true (n+8) u.env u.stmt) s =
      .ok .normal {s.assign cell v with region := 0}

private theorem aliasStep {id : Nat} {kind : DeclKind} {x source : Name} {env : Env} {dest src : Addr}
    (lexical : kind ≠ .var) (destLookup : env.vars.lookup x = some dest)
    (sourceLookup : env.vars.lookup source = some src) (n : Nat) (s : State w) (v : Val)
    (initialized : (s.cellAt src).bind Binding.value = some v) :
    CoreJS.inRegion id (Machine.execStmt true (n+8) env (.decl kind x (.var source))) s =
      .ok .normal {s.assign dest v with region := 0} := by
  have readLive (t : State w) (live : (t.cellAt src).bind Binding.value = some v) :
      readVar env source t = .ok v t := by
    obtain ⟨⟨stored, mutable⟩, cell, valueLive⟩ := Option.bind_eq_some_iff.mp live
    cases stored with
    | none => simp at valueLive
    | some found =>
      have equal : found = v := by simpa [cell] using valueLive
      subst found
      simp [readVar, sourceLookup, M.bind_apply, getState, cell]
      rfl
  have mappedRead (t : State w) (live : (t.cellAt src).bind Binding.value = some v) :
      ((fun a => ((Control.ret (Ret.val a), []) : Next)) <$> readVar env source) t =
        .ok (.ret (.val v), []) t := by
    simp only [Functor.map, readLive t live]
    rfl
  have guardedRead (t : State w) (live : (t.cellAt src).bind Binding.value = some v) :
      guarded (do give (.val (← readVar env source))) t = .ok (.ret (.val v), []) t := by
    simp [guarded, attempt, give, M.bind_apply, mappedRead t live]
    rfl
  have nextRead (t : State w) (live : (t.cellAt src).bind Binding.value = some v) :
      (((Next.over [.declStmt env kind x] <$> guarded (do give (.val (← readVar env source)))) : M w Next) t) =
        .ok (.ret (.val v), [.declStmt env kind x]) t := by
    change (guarded (do give (.val (← readVar env source))) >>= fun next =>
      pure (Next.over [.declStmt env kind x] next)) t = _
    rw [M.bind_apply, guardedRead t live]
    rfl
  have runVar (t : State w) (live : (t.cellAt src).bind Binding.value = some v) :
      (Machine.run true (n+7) (.expr env (.var source), [.declStmt env kind x]) : M w Ret) t =
        (Machine.run true (n+6) (.ret (.val v), [.declStmt env kind x]) : M w Ret) t := by
    have lookup :
        (Machine.run true (n+7) (.expr env (.var source), [.declStmt env kind x]) : M w Ret) =
          (Next.over [.declStmt env kind x] <$> guarded (do give (.val (← readVar env source))) >>= Machine.run true (n+6)) := rfl
    rw [lookup]
    simp only [M.bind_apply, nextRead t live]
  have execAt (t : State w) (live : (t.cellAt src).bind Binding.value = some v) :
      (Machine.execStmt true (n+8) env (.decl kind x (.var source)) : M w Flow) t =
        (((Next.over [] <$> guarded (do
          if kind == .var then writeVar env x v else initVar env x v
          give (.flow .normal))) >>=
          Machine.run true (n+5) >>= Ret.flow?) t) := by
    unfold Machine.execStmt
    change ((Machine.run true (n+7) (.expr env (.var source), [.declStmt env kind x]) : M w Ret) >>= Ret.flow?) t = _
    simp only [M.bind_apply]
    rw [runVar t live]
    rfl
  unfold CoreJS.inRegion
  simp only [M.bind_apply, modifyState]
  have live : (({s with region := id + 1} : State w).cellAt src).bind Binding.value = some v := by
    simpa [State.cellAt] using initialized
  rw [execAt _ live]
  cases kind with
  | var => exact (lexical rfl).elim
  | let_ | «const» =>
    simp only [initVar, destLookup]
    rfl

private def aliasRead? : (u : LinkedUnit) → Option (AliasRead u)
  | (id, .decl kind x (.var source), env) => do
    if lexical : kind ≠ .var then
      match destLookup : env.vars.lookup x, sourceLookup : env.vars.lookup source with
      | some dest, some src =>
        return ⟨dest, src, by
          intro w n s v initialized
          exact aliasStep lexical destLookup sourceLookup n s v initialized⟩
      | _, _ => none
    else none
  | _ => none

private theorem commuteAliasAt {a b : LinkedUnit} (x : AliasRead a) (y : Write b)
    (destDifferent : x.cell ≠ y.cell) (sourceDifferent : x.source ≠ y.cell)
    (n : Nat) (s : State w) (v : Val)
    (initialized : (s.cellAt x.source).bind Binding.value = some v) :
    (Machine.runUnits true (n+8) [a, b] : M w Unit) s =
      Machine.runUnits true (n+8) [b, a] s := by
  have one := x.step w n s v initialized
  have two := y.step w n s
  have twoAfter := y.step w n {s.assign x.cell v with region := 0}
  have liveAfter : (({s.assign y.cell y.value with region := 0} : State w).cellAt x.source).bind Binding.value =
      some v := by
    change ((s.assign y.cell y.value).cellAt x.source).bind Binding.value = some v
    rw [State.cellAt_assign_other s y.cell y.value x.source sourceDifferent]
    exact initialized
  have oneAfter := x.step w n {s.assign y.cell y.value with region := 0} v liveAfter
  obtain ⟨i, stmtA, envA⟩ := a
  obtain ⟨j, stmtB, envB⟩ := b
  simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at one two twoAfter oneAfter
  have states :
      {({s.assign x.cell v with region := 0}).assign y.cell y.value with region := 0} =
        {({s.assign y.cell y.value with region := 0}).assign x.cell v with region := 0} := by
    simpa only [State.assign] using
      congrArg (fun t : State w => {t with region := 0})
        (s.assign_comm x.cell y.cell v y.value destDifferent)
  simp only [Machine.runUnits, M.bind_apply, one, two, twoAfter, oneAfter]
  rw [states]

private def aliasFirst? (a b : LinkedUnit) (n : Nat) (s : State w) :
    Option (PLift (Machine.runUnits true (n+8) [a, b] s =
      Machine.runUnits true (n+8) [b, a] s)) := do
  let alias ← aliasRead? a
  let literal ← write? b
  if distinct : alias.cell ≠ literal.cell ∧ alias.source ≠ literal.cell then
    match initialized : (s.cellAt alias.source).bind Binding.value with
    | none => none
    | some v => return ⟨commuteAliasAt alias literal distinct.1 distinct.2 n s v initialized⟩
  else none

/-- Only the two exchanged units have to be total. The surrounding
schedule can suspend, throw, stop or leave work in the FIFO. -/
theorem commute {a b : LinkedUnit} (x : Write a) (y : Write b) (different : x.cell ≠ y.cell)
    (pre tail : List LinkedUnit) (n : Nat) :
    (Machine.runUnits true (n+8) (pre ++ a :: b :: tail) : M w Unit) =
      Machine.runUnits true (n+8) (pre ++ b :: a :: tail) := by
  rw [append, append]
  apply M.bind_congr rfl
  intro _
  funext s
  obtain ⟨i, first, left⟩ := a
  obtain ⟨j, second, right⟩ := b
  have one := x.step w n
  have two := y.step w n
  simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at one two
  simp only [Machine.runUnits, M.bind_apply, one, two]
  exact congrArg (Machine.runUnits true (n+8) tail)
    (congrArg (fun t : State w => {t with region := 0}) (s.assign_comm _ _ _ _ different))

abbrev EqualRuns (us vs : List LinkedUnit) :=
  ∀ (w : World) n, (Machine.runUnits true (n+8) us : M w Unit) = Machine.runUnits true (n+8) vs

private def replay (us : List LinkedUnit) :
    List Nat → Option (Σ out : List LinkedUnit, PLift (EqualRuns us out))
  | [] => some ⟨us, ⟨fun _ _ => rfl⟩⟩
  | index :: rest => do
    match split : us.drop index with
    | a :: b :: tail =>
      let x ← write? a
      let y ← write? b
      if different : x.cell ≠ y.cell then
        let ⟨out, ⟨more⟩⟩ ← replay (us.take index ++ b :: a :: tail) rest
        return ⟨out, ⟨by
          intro w n
          refine Eq.trans ?_ (more w n)
          have cut := List.take_append_drop index us
          rw [split] at cut
          exact (congrArg (Machine.runUnits true (W := w) (n+8)) cut.symm).trans
            (commute x y different _ _ n)⟩⟩
      else none
    | _ => none

/-- Recheck the complete target, including final captures and the scope
condition needed by the ordered-machine suffix theorem. -/
private structure FinalMatch (out target : List LinkedUnit) : Type where
  same : SameUnits out target
  compatible : OrderedMachine.compatible out target = true

private def finalMatch? (out target : List LinkedUnit) : Option (FinalMatch out target) := do
  let ⟨same⟩ ← sameUnits? out target
  if compatible : OrderedMachine.compatible out target then
    return ⟨same, compatible⟩
  else none

private theorem reachedSwapAt {us next pre tail : List LinkedUnit} {a b : LinkedUnit}
    {n : Nat} {initial reached : State w}
    (ran : Machine.runUnits true (n+8) pre initial = .ok () reached)
    (pair : Machine.runUnits true (n+8) [a, b] reached =
      Machine.runUnits true (n+8) [b, a] reached)
    (left : us = pre ++ ([a, b] ++ tail))
    (right : next = pre ++ ([b, a] ++ tail)) :
    Machine.runUnits true (n+8) us initial = Machine.runUnits true (n+8) next initial := by
  rw [left, right]
  change Machine.runUnits true (n+8) (pre ++ ([a, b] ++ tail)) initial =
    Machine.runUnits true (n+8) (pre ++ ([b, a] ++ tail)) initial
  rw [append, append (n+8) pre ([b, a] ++ tail)]
  simp only [M.bind_apply, ran, append (n+8) [a, b] tail,
    append (n+8) [b, a] tail, pair]

private def replayAt (n : Nat) (initial : State w) (us : List LinkedUnit) :
    List Nat → Option (Σ out : List LinkedUnit,
      PLift (Machine.runUnits true (n+8) us initial = Machine.runUnits true (n+8) out initial))
  | [] => some ⟨us, ⟨rfl⟩⟩
  | index :: rest => do
    match split : us.drop index with
    | a :: b :: tail => do
      let pre := us.take index
      let next := pre ++ b :: a :: tail
      let step : Option (PLift (Machine.runUnits true (n+8) us initial =
          Machine.runUnits true (n+8) next initial)) :=
        (do
          let x ← write? a
          let y ← write? b
          if different : x.cell ≠ y.cell then
            have left : us = pre ++ a :: b :: tail := by
              have cut := List.take_append_drop index us
              rw [split] at cut
              exact cut.symm
            return ⟨by rw [left]; exact congrFun (commute x y different pre tail n) initial⟩
          else none) <|>
        (do
          match ran : Machine.runUnits true (n+8) pre initial with
          | .ok () reached =>
            let ⟨pair⟩ ← aliasFirst? a b n reached <|>
              (aliasFirst? b a n reached).map (fun ⟨reverse⟩ => ⟨reverse.symm⟩)
            have left : us = pre ++ ([a, b] ++ tail) := by
              have cut := List.take_append_drop index us
              rw [split] at cut
              exact cut.symm
            have right : next = pre ++ ([b, a] ++ tail) := by simp [next, pre]
            return ⟨reachedSwapAt ran pair left right⟩
          | _ => none)
      let ⟨step⟩ ← step
      let ⟨out, ⟨more⟩⟩ ← replayAt n initial next rest
      return ⟨out, ⟨step.trans more⟩⟩
    | _ => none
/-- Replay adjacent exchanges at one concrete start state. Literal writes
commute for every state. An alias/literal pair is accepted only after the
current schedule's own prefix reaches a state with an initialized source.
Each checked step is composed with the rest of the script before the final
capture and scope checks are applied. -/
def checkSchedule? (us vs : List LinkedUnit) (n : Nat) (initial : State w) :
    Option (PLift (Machine.runUnits true (n+8) us initial =
      Machine.runUnits true (n+8) vs initial)) := do
  let script ← ExactProjectedSwap.exchanges (us.map (·.id)) 0 (vs.map (·.id))
  let ⟨out, ⟨steps⟩⟩ ← replayAt n initial us script
  let ⟨same, compatible⟩ ← finalMatch? out vs
  return ⟨steps.trans (congrFun (OrderedMachine.run_same same compatible n) initial)⟩

/-- Backward-compatible name for a reached-state schedule check. -/
def checkReached? (us vs : List LinkedUnit) (n : Nat) (initial : State w) :=
  checkSchedule? us vs n initial

/-- Universal literal exchange script, checked against final captures and
suffix scopes. Conditional aliases use `checkSchedule?` instead. -/
def checkStatic? (us vs : List LinkedUnit) : Option (PLift (EqualRuns us vs)) := do
  let script ← ExactProjectedSwap.exchanges (us.map (·.id)) 0 (vs.map (·.id))
  let ⟨out, ⟨steps⟩⟩ ← replay us script
  let ⟨same, compatible⟩ ← finalMatch? out vs
  return ⟨fun w n => (steps w n).trans (OrderedMachine.run_same same compatible n)⟩

/-- Backward-compatible name for the universal literal checker. -/
def check? (us vs : List LinkedUnit) : Option (PLift (EqualRuns us vs)) :=
  checkStatic? us vs

end EsmSplit.Approaches.Operations.MachineExchange
