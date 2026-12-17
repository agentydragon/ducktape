module

public import Operations.LexicalExchange
public import Operations.MachineCapture
public import Operations.StableProjection
public import EsmSplit.CoreJS.RegExpFactory

public section

namespace EsmSplit.Approaches.Operations.StableRead

open CoreJS CoreJS.LinkedBehavior

inductive Step (ps : List HostPromise) (ready : State World.probe) :
    List LinkedUnit → List LinkedUnit → Prop where
  | exactRuns {us vs} (runs : ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready us vs) : Step ps ready us vs
  | batch {us vs} (checked : ExactProjectedSwap.VarCallBatch ready us vs) : Step ps ready us vs
  | single {pre a b} (checked : ExactProjectedSwap.VarCallPair ready pre a b) :
      Step ps ready (pre ++ [a,b]) (pre ++ [b,a])
  | constant {pre a b} (checked : ExactProjectedSwap.ConstantCallPair ready pre a b) :
      Step ps ready (pre ++ [a,b]) (pre ++ [b,a])
  | aliases (pre : List LinkedUnit) {a b} (cert : ExactProjectedSwap.AliasPair ready a b) :
      Step ps ready (pre ++ [a,b]) (pre ++ [b,a])
  | partner {pre a b} (checked : ExactProjectedSwap.AliasLocalPair ready pre a b) :
      Step ps ready (pre ++ [a,b]) (pre ++ [b,a])
  | append {pre a b} (cert : AppendExchange.Certificate ready pre a b) :
      Step ps ready (pre ++ [a,b]) (pre ++ [b,a])
  | capture {a b} (first : MachineCapture.First ps ready a b) : Step ps ready [a,b] [b,a]
  | reverseCapture {a b} (first : MachineCapture.First ps ready a b) : Step ps ready [b,a] [a,b]

abbrev Trace (ps : List HostPromise) (ready : State World.probe) :=
  ExactProjectedSwap.ExchangeTrace (Step ps ready)

inductive Replay (ps : List HostPromise) (ready : State World.probe) (a b : List LinkedUnit) : Type where
  | raw (trace : Trace ps ready a b)
  | projected (saved : ∃ left right, ProjectionRows ps a left ∧
      ProjectionRows ps b right ∧ Trace ps ready left right)

private def captureFirst? (ps : List HostPromise) (ready : State World.probe) :
    (a b : LinkedUnit) → Option (PLift (MachineCapture.First ps ready a b))
  | (i, .decl .var x e, env), (_, .decl .const y (.num _), scope) => do
    let capture ← MachineIntrinsicBudget.capture? ps ready i env x e
    let some marker := (scope.vars.lookup y).attach | none
    let .isTrue apart := (inferInstance : Decidable (capture.dest ≠ marker.val)) | none
    return ⟨.read capture rfl marker.property apart⟩
  | _, _ => none

/-- Discharge this exchange on the original rows without synthesizing
padded expressions. Only the initial pair has the checked link state. -/
def capture? (ps : List HostPromise) : (ready : State World.probe) → (pre : List LinkedUnit) →
    (a b : LinkedUnit) → Option (PLift (Step ps ready (pre ++ [a,b]) (pre ++ [b,a])))
  | ready, [], a, b =>
    match captureFirst? ps ready a b with
    | some ⟨first⟩ => some ⟨.capture first⟩
    | none => do
      let ⟨back⟩ ← captureFirst? ps ready b a
      return ⟨.reverseCapture back⟩
  | _, _ :: _, _, _ => none

/-- Retry the exact checker on proof-only projections. Preserve the original
diagnostic on failure; no substituted unit reaches the emitter. -/
def checkPlan (ps : List HostPromise) (ready : State World.probe) (a b : List LinkedUnit)
    (plan : Option ExchangeScript.Plan) :
    Except ExactProjectedSwap.ExchangeRefusal (Replay ps ready a b) := do
  let rule (pre : List LinkedUnit) (x y : LinkedUnit) :
      Option (PLift (Step ps ready (pre ++ [x,y]) (pre ++ [y,x]))) :=
    ((ExactProjectedSwap.liftRule (HostPromise.Worlds ps) LexicalExchange.check? ready pre x y).map
      fun ⟨h⟩ => ⟨.exactRuns h⟩) <|> capture? ps ready pre x y <|>
      ((RegExpFactory.check? ps ready pre x y).map fun ⟨h⟩ => ⟨.exactRuns h⟩)
  let replay := ExactProjectedSwap.checkTraceWith (P := HostPromise.Worlds ps) (ready := ready)
    (Step := Step ps ready) Step.exactRuns Step.batch Step.single Step.constant Step.aliases Step.partner Step.append rule
  match replay a b plan with
  | .ok (_, ⟨trace⟩) => return .raw trace
  | .error reason =>
    unless !ps.isEmpty && a.any (fun u => match u.stmt with
        | .decl _ _ (.new (.prim (.globalRef "RegExp") []) [.str _])
        | .decl _ _ (.get (.prim (.globalRef _) []) (.str _)) => true
        | _ => false) do throw reason
    let .ok (_, ⟨trace⟩) := replay
        (projected ps a) (projected ps b) plan |
      throw reason
    return .projected ⟨_, _, projectedRows ps a, projectedRows ps b, trace⟩

/-- Explicit scripts replay exactly the positions supplied by the caller. -/
def check (ps : List HostPromise) (ready : State World.probe) (a b : List LinkedUnit)
    (plan : Option (List Nat)) : Except ExactProjectedSwap.ExchangeRefusal (Replay ps ready a b) :=
  checkPlan ps ready a b (plan.map ExchangeScript.Plan.ofList)

end EsmSplit.Approaches.Operations.StableRead

end
