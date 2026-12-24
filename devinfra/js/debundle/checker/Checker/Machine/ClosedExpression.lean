module

public import Checker.Machine.Collection
public import Checker.Machine.Projection

public section

namespace Debundle.Checker.MachineClosedExpression

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine MachineRegion

/-- A derivation that reads no cell has one value and cost in every store.
[EvaluateStringOrNumericBinaryExpression](https://tc39.es/ecma262/#sec-evaluatestringornumericbinaryexpression)
finishes the left operand before the right. The derivation adds their costs
and applies the model's operator only when it cannot run code, throw or
consult the host's object classifier. -/
theorem operand {u w : World} {ready : State u} {entries : List StableIntrinsic} {env : Env}
    {e : Expr} {v : Val} {cost r : Nat} {R : Addr → Prop}
    (h : MachineProjection.Derivation entries ready env e v [] cost)
    (hw : StableIntrinsic.Worlds entries w) : Operand w r R env e :=
  Operand.evaluates fun _ => h.read hw (fun _ mem => absurd mem List.not_mem_nil)

def check? (ps : List HostPromise) (s : State World.probe) (env : Env) (e : Expr) :
    Option (MachineCollection.Initializer ps s env e) := do
  match ← MachineProjection.intrinsic? (HostPromise.intrinsics ps) s env e with
  | ⟨value,cost,_,[],source⟩ =>
    return ⟨⟨cost,value,s,
      fun _ hw _ => source.read (HostPromise.intrinsics_worlds hw) (fun _ mem => absurd mem List.not_mem_nil)⟩,
      fun _ hw _ => operand source (HostPromise.intrinsics_worlds hw)⟩
  | _ => none

/-- The declarations this rule can carry across host-visible work. -/
def declares (ps : List HostPromise) (s : State World.probe) : LinkedUnit → Bool
  | (id,.decl _ name e,env) => LinkedBehavior.inRegion (id+1) env name && (check? ps s env e).isSome
  | _ => false

end Debundle.Checker.MachineClosedExpression

end
