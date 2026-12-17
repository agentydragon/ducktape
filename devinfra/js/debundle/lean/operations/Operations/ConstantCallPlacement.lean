module

public import Operations.LexicalExchange
public import Operations.MachineSchedule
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

/-- Inspect the callee after the copy, so calling the saved binding is
handled by the same check as calling the original one. Both schedules
must subsequently agree on the actual target captures, including the copy. -/
private def saved? (s : State World.probe) : (us : List LinkedUnit) →
    Option ((out : List LinkedUnit) × PLift (Runs s us out))
  | [a,b] => do
    return ⟨[b,a], ← pair? s a b⟩
  | [(id, .decl .const x (.var f), env), a, b] => do
    let r ← SharedPrefix.resolve? env x (.var f)
    let ⟨budget, written⟩ ← MachineDeclaration.lexicalBudget? s id (kind := .const) (by decide) r
    let ⟨swapped⟩ ← pair? budget.next a b
    let row : LinkedUnit := (id, .decl .const x (.var f), env)
    return ⟨[row,b,a], ⟨⟨by
      intro w d n
      obtain ⟨v, value, next⟩ := written.2
      have ran := LexicalExchange.postWrite (id := id) r (by decide : DeclKind.const ≠ .var) value w d n
      rw [← next] at ran
      rw [runUnits_cons_apply n _ [a,b], runUnits_cons_apply n _ [b,a], ran]
      by_cases low : n < 2 <;> simp only [low, ↓reduceIte] <;> first | rfl | exact swapped.eval w d n
    , by
      intro w d n
      have ran := budget.run (n+2) w trivial d
      change ((inRegion id (Machine.execStmt (n+2) env (.decl .const x (.var f))) >>= fun _ =>
        Machine.runUnits (n+2) [a,b]) (linkState w d s)) = _
      change _ = ((inRegion id (Machine.execStmt (n+2) env (.decl .const x (.var f))) >>= fun _ =>
        Machine.runUnits (n+2) [b,a]) (linkState w d s))
      simp only [M.bind_apply, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt] at ran ⊢
      rw [ran]
      by_cases low : n+2 < budget.threshold <;> simp only [low, ↓reduceIte] <;>
        first | rfl | exact swapped.machine w d n⟩⟩⟩
  | _ => none

private def exchanged? (s : State World.probe) (us vs : List LinkedUnit) : Option (PLift (Runs s us vs)) := do
  let ⟨out, ⟨step⟩⟩ ← saved? s us
  let ⟨ordered⟩ ← (MachineExchange.checkOrdered out vs).toOption
  return ⟨⟨fun w d n => (step.eval w d n).trans (congrFun (runUnits_same n ordered.same) _),
    fun w d n => (step.machine w d n).trans (congrFun (ordered.runs w n) _)⟩⟩

/-- Only the call and its marker may move, optionally after a saved binding. The checked suffix covers
every remaining row, including scope changes and abrupt completions. -/
def check? (work : MachineFamily.Prepared p q) (saved : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (MachineFamily.Checked p q × PLift (∀ w d fuel,
      runUnits fuel work.rows.before.units (linkState w d work.pair.before.ready) =
        runUnits fuel work.rows.after.units (linkState w d work.pair.before.ready))) := do
  let us := work.rows.before.units
  let vs := work.rows.after.units
  let ⟨swapped⟩ ← exchanged? work.pair.before.ready (us.take work.count) (vs.take work.count)
  let ⟨boundary⟩ ← saved.get
  let evidence ← (MachineFamily.checkedSuffix work (some ⟨boundary⟩)).toOption
  let checked := evidence.down.left
  let .isTrue start := (inferInstance : Decidable
    (OrderedMachine.sameStart work.rows.before.full work.rows.after.full = true)) | none
  have tail := checked.tail.same
  rw [work.rows.before.active_eq, work.rows.after.active_eq] at tail
  return (⟨boundary.exported, checked.beforeAll boundary.empty
    (by rwa [work.rows.before.all_eq, work.rows.after.all_eq])
    (by rw [work.rows.before.active_eq, work.rows.after.active_eq]; exact swapped.machine)⟩, ⟨by
      intro w d n
      change runUnits n us _ = runUnits n vs _
      rw [← List.take_append_drop work.count us, ← List.take_append_drop work.count vs,
        runUnits_append, runUnits_append, runUnits_same n tail, M.bind_apply, M.bind_apply, swapped.eval w d n]⟩)

end EsmSplit.Approaches.Operations.ConstantCallPlacement

end
