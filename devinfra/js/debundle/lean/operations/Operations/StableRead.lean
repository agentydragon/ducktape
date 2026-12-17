module

public import Operations.LexicalExchange
public import Operations.MachineCapture
public import Operations.StableProjection
public import EsmSplit.CoreJS.RegExpFactory
public import EsmSplit.CoreJS.StableIntrinsic

public section

namespace EsmSplit.Approaches.Operations.StableRead

open CoreJS CoreJS.LinkedBehavior

inductive Replay (ps : List HostPromise) (ready : State World.probe) (a b : List LinkedUnit) : Type where
  | raw (trace : ExactProjectedSwap.TraceFor (HostPromise.Worlds ps) ready a b)
  | projected (saved : ∃ left right, ProjectionRows ps a left ∧
      ProjectionRows ps b right ∧ ExactProjectedSwap.TraceFor (HostPromise.Worlds ps) ready left right)

/-- Use the original read for publication. The evaluator needs four ticks
here, independently of the ten-tick machine budget. Both orders run out
of fuel before returning a pair of successful declarations below four. -/
private theorem captureSwap {w : World} {entry : StableIntrinsic} {s : State w}
    {x y : Name} {env scope : Env} {dest marker : Addr} {kind : DeclKind}
    (promised : entry.Satisfied w) (direct : entry.DirectRead)
    (bound : env.vars.lookup x = some dest) (access : MachineIntrinsicBudget.Access s dest kind)
    (target : scope.vars.lookup y = some marker) (apart : dest ≠ marker)
    {rhs : Expr} {value : Val} (literalValue : rhs.literalValue? = some value) (i j fuel : Nat) :
    let capture : LinkedUnit := (i, .decl kind x entry.readExpr, env)
    let literal : LinkedUnit := (j, .decl .const y rhs, scope)
    runUnits fuel [capture, literal] s = runUnits fuel [literal, capture] s := by
  intro capture literal
  have mark (n : Nat) (t : State w) :
      unitStep (n+2) literal t = .ok .normal {t.assign marker value with region := 0} := by
    simp only [literal, unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion,
      execStmt, evalExpr_literalValue literalValue, pure_bind, initVar, target]
    rfl
  let v := entry.property.value.val
  have save (n : Nat) (t : State w) (cell : t.cellAt dest = s.cellAt dest) :
      unitStep (n+4) capture t = .ok .normal {t.assign dest v with region := 0} := by
    cases access with
    | var live =>
      have active : ({t with region := i+1} : State w).cellAt dest = _ := cell.trans live
      simp only [capture, unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion,
        execStmt, StableIntrinsic.evalRead_ok promised direct, pure_bind, writeVar, bound,
        M.bind_apply, getState, modifyState, active]
      rfl
    | lexical lex _ =>
      cases kind with
      | var => contradiction
      | let_ | «const» =>
        simp only [capture, unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion,
          execStmt, StableIntrinsic.evalRead_ok promised direct, pure_bind, initVar, bound]
        rfl
  match fuel with
  | 0 | 1 => cases kind <;> rfl
  | 2 | 3 =>
    rw [runUnits_cons_apply _ literal, mark]
    cases kind <;> rfl
  | n+4 =>
    have kept : ({s.assign marker value with region := 0} : State w).cellAt dest =
        s.cellAt dest := s.cellAt_assign_other marker value dest apart
    have states :
        {({s.assign dest v with region := 0}).assign marker value with region := 0} =
          {({s.assign marker value with region := 0}).assign dest v with region := 0} := by
      simpa only [State.assign] using congrArg (fun t : State w => {t with region := 0})
        (s.assign_comm dest marker v value apart)
    simp only [runUnits_cons_apply, save n s rfl, mark (n+2), save n _ kept, states]

theorem firstRuns {ps : List HostPromise} {ready : State World.probe} {a b : LinkedUnit}
    (first : MachineCapture.First ps ready a b) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready [a,b] [b,a] := by
  cases first with
  | @read i j env scope x y kind e rhs value dest capture literal marker apart =>
    intro w hw d n
    obtain ⟨entry, mem, same, direct⟩ := capture.descriptor
    rw [same]
    have access : MachineIntrinsicBudget.Access (linkState w d ready) capture.dest kind := by
      cases capture.access with
      | var live => exact .var live
      | lexical lex present => exact .lexical lex present
    exact captureSwap (HostPromise.intrinsics_worlds hw entry mem) direct capture.bound
      access marker apart literal _ _ n

private def captureFirst? (ps : List HostPromise) (ready : State World.probe) :
    (a b : LinkedUnit) → Option (PLift (ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready [a,b] [b,a]))
  | (i, .decl .var x e, env), (_, .decl .const y (.num _), scope) => do
    let capture ← MachineIntrinsicBudget.capture? ps ready i env x e
    let some marker := (scope.vars.lookup y).attach | none
    let .isTrue apart := (inferInstance : Decidable (capture.dest ≠ marker.val)) | none
    return ⟨firstRuns (.read capture rfl marker.property apart)⟩
  | _, _ => none

/-- Discharge this exchange on the original rows without synthesizing
padded expressions. Only the initial pair has the checked link state. -/
def capture? (ps : List HostPromise) : ExactProjectedSwap.RuleFor (HostPromise.Worlds ps)
  | ready, [], a, b =>
    match captureFirst? ps ready a b with
    | some proof => some proof
    | none => do
      let ⟨back⟩ ← captureFirst? ps ready b a
      return ⟨fun w hw d n => (back w hw d n).symm⟩
  | _, _ :: _, _, _ => none

/-- Retry the exact checker on proof-only projections. Preserve the original
diagnostic on failure; no substituted unit reaches the emitter. -/
def check (ps : List HostPromise) (ready : State World.probe) (a b : List LinkedUnit)
    (plan : Option (List Nat)) :
    Except ExactProjectedSwap.ExchangeRefusal (Replay ps ready a b) := do
  let rule : ExactProjectedSwap.RuleFor (HostPromise.Worlds ps) := fun state pre x y =>
    ExactProjectedSwap.liftRule _ LexicalExchange.check? state pre x y <|>
      capture? ps state pre x y <|> RegExpFactory.check? ps state pre x y
  match ExactProjectedSwap.checkTraceFor rule ready a b plan with
  | .ok (_, ⟨trace⟩) => return .raw trace
  | .error reason =>
    unless !ps.isEmpty && a.any (fun u => match u.stmt with
        | .decl _ _ (.new (.prim (.globalRef "RegExp") []) [.str _])
        | .decl _ _ (.get (.prim (.globalRef _) []) (.str _)) => true
        | _ => false) do throw reason
    let .ok (_, ⟨trace⟩) := ExactProjectedSwap.checkTraceFor rule ready
        (projected ps a) (projected ps b) plan |
      throw reason
    return .projected ⟨_, _, projectedRows ps a, projectedRows ps b, trace⟩

end EsmSplit.Approaches.Operations.StableRead

end
