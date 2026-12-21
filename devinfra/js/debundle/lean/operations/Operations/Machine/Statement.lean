module

public import Operations.Arithmetic.Placement
public import Operations.Machine.CallRow
public import Operations.DenseDecision
public import Operations.ForwardedClosure
public import Operations.RecordRotation
public import Operations.Machine.RegExp
public import Operations.Machine.StringAppendPlacement
public import Operations.Machine.LiveBindings
public import Operations.Machine.Prefix
public import Operations.Machine.Scope.Check

public section

namespace EsmSplit.Approaches.Operations.Statement

open CoreJS CoreJS.LinkedBehavior

/-- Each step proves its exact exhaustion threshold and post-state in
the state produced by the previous step, regardless of syntax. -/
private def basic? (nativeSpread : Bool) (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.Budget s u) :=
  (MachineLiveBindings.evidence u).ordinary nativeSpread s <|> MachineStringAppendPlacement.retained? s u <|>
    ArithmeticPlacement.row? s u <|> DenseDecision.record? s u <|>
    ForwardedClosure.step? s u <|> CallRow.check? s u

/-- Lift any normal expression law over a discarded number. The machine
spends three transitions before the right operand. An await statement
may suspend at entry, so require its ordinary expression frame. -/
def sequence {s : State World.probe} {id : Nat} {env : Env} {e : Expr}
    (k : Float) (enters : MachineScope.enters e = true) (b : MachineDeclaration.Budget s (id, .expr e, env)) :
    MachineDeclaration.Budget s (id, .expr (.seq (.num k) e), env) :=
  ⟨b.threshold+3, b.next, by
    intro fuel w hw d
    match fuel with
    | 0 | 1 | 2 => rfl
    | n+3 =>
      simp only [Nat.add_lt_add_iff_right]
      cases n with
      | zero => exact b.run 0 w hw d
      | succ n =>
        have step := b.run (n+1) w hw d
        simp only [LinkedUnit.env, LinkedUnit.stmt, Machine.execStmt, MachineScope.enterExpr e enters] at step
        exact step⟩

private def expression? (nativeSpread : Bool) (s : State World.probe) (id : Nat) (env : Env) :
    (e : Expr) → Option (MachineDeclaration.Budget s (id, .expr e, env))
  | .seq (.num k) e => do
    if h : MachineScope.enters e then
      return sequence k h (← expression? nativeSpread s id env e)
    else none
  | e => basic? nativeSpread s (id, .expr e, env)

def row? (nativeSpread : Bool) (s : State World.probe) : (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .expr e, env) => expression? nativeSpread s id env e
  | u => basic? nativeSpread s u

/-- A descriptor read contributes exactly the derived value, cost and
destination. No fact about a neighboring declaration is required. -/
private def capture? (ps : List HostPromise) (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s u)
  | (id,.decl kind x e,env) => do
    let c ← MachineIntrinsicBudget.capture? ps s env x e kind
    return ⟨c.source.cost+3, {s.assign c.dest c.source.value with region := 0}, by
      intro fuel w hw d
      have read := c.source.derivation.read (s := {linkState w d s with region := id+1})
        (HostPromise.intrinsics_worlds hw) (fun _ _ => rfl)
      exact MachineProjection.Reads.declarationBudget (s := linkState w d s) (id := id)
        read c.bound c.access.live fuel⟩
  | _ => none

theorem noPromises (w : World) (_ : True) : HostPromise.Worlds [] w :=
  fun _ h => nomatch h

private def additional? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :=
  MachineRegExp.row? ps s u <|> capture? ps s u <|>
    RecordRotation.readBudget? ps (fun _ hw => hw) s u

/-- The tag is computed from the proof used, not the presence of promises
on the command line. A conditional row restricts the whole prefix. -/
abbrev Domain (ps : List HostPromise) (used : Bool) (w : World) :=
  used = true → HostPromise.Worlds ps w

def step? (nativeSpread : Bool) (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :
    Option ((used : Bool) × MachineDeclaration.BudgetFor (Domain ps used) s u) := do
  if let some b := row? nativeSpread s u then
    return ⟨false,b.threshold,b.next,fun fuel w _ => b.run fuel w trivial⟩
  if let some b := additional? [] s u then
    return ⟨false,b.threshold,b.next,fun fuel w _ => b.run fuel w (noPromises w trivial)⟩
  guard (!ps.isEmpty)
  let b ← additional? ps s u
  return ⟨true,b.threshold,b.next,fun fuel w hw => b.run fuel w (hw rfl)⟩

end EsmSplit.Approaches.Operations.Statement
end
