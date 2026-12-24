module

public import Checker.Arithmetic.Placement
public import Checker.DenseDecision
public import Checker.Machine.RegExp
public import Checker.Machine.StringAppendPlacement
public import Checker.Machine.Prefix
public import Checker.Machine.Discard
public import Checker.PromiseDomain

public section

namespace Debundle.Checker.Statement

open CoreJS CoreJS.LinkedBehavior

/-- Each step proves its exact exhaustion threshold and post-state in
the state produced by the previous step, regardless of syntax. -/
private def basic? (nativeSpread : Bool) (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.Budget s u) :=
  MachinePrefix.formRow? nativeSpread s u <|> MachineStringAppendPlacement.retained? s u <|>
    ArithmeticPlacement.row? s u <|> DenseDecision.record? s u

def sequence {s : State World.probe} {id : Nat} {env : Env} {a e : Expr} {v : Val}
    (hit : a.literalValue? = some v) (enters : MachineScope.enters e = true)
    (b : MachineDeclaration.Budget s (id, .expr e, env)) :
    MachineDeclaration.Budget s (id, .expr (.seq a e), env) :=
  ⟨b.threshold+3, b.next, by
    intro fuel w hw d
    match fuel with
    | 0 | 1 | 2 => rfl
    | n+3 =>
      simp only [LinkedUnit.env, LinkedUnit.stmt, Discard.statement hit enters, Nat.add_lt_add_iff_right]
      exact b.run n w hw d⟩

private def expression? (nativeSpread : Bool) (s : State World.probe) (id : Nat) (env : Env) :
    (e : Expr) → Option (MachineDeclaration.Budget s (id, .expr e, env))
  | .seq a e => do
    match hit : a.literalValue? with
    | none => none
    | some _ =>
      if h : MachineScope.enters e then
        return sequence hit h (← expression? nativeSpread s id env e)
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

/-- A read of a key that the receiver lacks, where the promises say that
`Object.prototype` lacks it too. -/
private def missing? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :
    Option (MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s u) :=
  (MachineDeclaration.updateWith? (fun key => ps.contains (.objectPrototypeOwnAbsent key)) s u).map fun x =>
    ⟨x.budget.threshold, x.budget.next, fun fuel w _ => x.budget.run fuel w trivial⟩

private def additional? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :=
  MachineRegExp.row? ps s u <|> capture? ps s u <|> missing? ps s u

/-- The rules by statement form, for what has no summary. -/
def form? (nativeSpread : Bool) (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :
    Option ((used : Bool) × MachineDeclaration.BudgetFor (Domain ps used) s u) := do
  if let some b := row? nativeSpread s u then
    return ⟨false,b.threshold,b.next,fun fuel w _ => b.run fuel w trivial⟩
  if let some b := additional? [] s u then
    return ⟨false,b.threshold,b.next,fun fuel w _ => b.run fuel w (noPromises w trivial)⟩
  guard (!ps.isEmpty)
  let b ← additional? ps s u
  return ⟨true,b.threshold,b.next,fun fuel w hw => b.run fuel w (hw rfl)⟩

def step? (nativeSpread : Bool) (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :
    Option ((used : Bool) × MachineDeclaration.BudgetFor (Domain ps used) s u) :=
  Footprint.budget? ps s u <|> form? nativeSpread ps s u

end Debundle.Checker.Statement
end
