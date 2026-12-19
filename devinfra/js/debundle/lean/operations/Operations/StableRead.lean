module

public import Operations.EffectBridge
public import Operations.MachineCapture
public import Operations.MachinePrefix
public import Operations.SharedPrefix
public import Operations.StableProjection
public import EsmSplit.CoreJS.RegExpFactory

public section

namespace EsmSplit.Approaches.Operations.StableRead

open CoreJS CoreJS.LinkedBehavior

inductive Step (ps : List HostPromise) (ready : State World.probe) :
    List LinkedUnit → List LinkedUnit → Prop where
  | projected {us vs} (step : Step ps ready (projected ps us) (projected ps vs)) : Step ps ready us vs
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
  | lexical {pre i j} {k l : DeclKind} {x y e f env env' next known}
      (a : SharedPrefix.ResolvedWrite env x e) (b : SharedPrefix.ResolvedWrite env' y f)
      (left : k ≠ .var) (right : l ≠ .var)
      (safe : a.dest ≠ b.dest ∧ b.dest ∉ a.source.reads ∧ a.dest ∉ b.source.reads)
      (prefixRun : MachinePrefix.Lexical ready [] pre next known)
      (live : ∀ c ∈ a.source.reads ++ b.source.reads, c ∈ known ∧
        ((next.cellAt c).bind Binding.value).isSome) :
      Step ps ready (pre ++ [(i, .decl k x e, env), (j, .decl l y f, env')])
        (pre ++ [(j, .decl l y f, env'), (i, .decl k x e, env)])
  | capture {pre a b} (walk : MachineCapture.Walk ps [a,b] [b,a] ready pre) :
      Step ps ready (pre ++ [a,b]) (pre ++ [b,a])

abbrev Trace (ps : List HostPromise) (ready : State World.probe) :=
  ExactProjectedSwap.ExchangeTrace (Step ps ready)

inductive Replay (ps : List HostPromise) (ready : State World.probe) (a b : List LinkedUnit) : Type where
  | raw (trace : Trace ps ready a b)

/-- Keep the resolved pair and its actual lexical prefix. A live input
from outside the prefix is insufficient evidence for a reordered read. -/
def lexical? (ps : List HostPromise) (ready : State World.probe) (pre : List LinkedUnit) :
    (a b : LinkedUnit) → Option (PLift (Step ps ready (pre ++ [a,b]) (pre ++ [b,a])))
  | a@(_, .decl k x e, env), b@(_, .decl l y f, env') => do
    let left ← EffectBridge.derive? a.stmt
    let right ← EffectBridge.derive? b.stmt
    let .isTrue ha := (inferInstance : Decidable (k ≠ .var)) | none
    let u ← SharedPrefix.resolve? env x e
    let .isTrue hb := (inferInstance : Decidable (l ≠ .var)) | none
    let v ← SharedPrefix.resolve? env' y f
    let ⟨safe⟩ ← EffectBridge.check? [left,right] 0 1 a b u.dest v.dest u.source.reads v.source.reads
    let budget ← MachinePrefix.lexicalBudget? ready pre
    if live : ∀ c ∈ u.source.reads ++ v.source.reads, c ∈ budget.known ∧
        ((budget.next.cellAt c).bind Binding.value).isSome then
      return ⟨.lexical u v ha hb safe budget.lexical live⟩
    else none
  | _, _ => none

/-- Resolve a promised property at the store reached by the original rows. -/
def capture? (ps : List HostPromise) (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (Step ps ready (pre ++ [a,b]) (pre ++ [b,a]))) :=
  (MachineCapture.crossing? ps ready pre a b).map fun h => ⟨.capture h.down⟩

/-- A proof-only replacement may justify one crossing. The trace still
advances the original rows and compares the submitted target verbatim. -/
private def projectedPair? (ps : List HostPromise) (ready : State World.probe)
    (pre : List LinkedUnit) (x y : LinkedUnit) :
    Option (PLift (Step ps ready (pre ++ [x,y]) (pre ++ [y,x]))) := do
  let a := (project ps x).1
  let b := (project ps y).1
  let step : Option (PLift (Step ps ready (projected ps pre ++ [a,b]) (projected ps pre ++ [b,a]))) :=
    ExactProjectedSwap.checkExchangeWithAppend ready (projected ps pre) a b
      (fun h => ⟨.exactRuns fun w _ => h w⟩) (fun h => some ⟨.append h⟩)
  let ⟨same⟩ ← step
  return ⟨.projected (by simpa [projected, a, b] using same)⟩

def checkPlan (ps : List HostPromise) (ready : State World.probe) (a b : List LinkedUnit)
    (plan : Option ExchangeScript.Plan) :
    Except ExactProjectedSwap.ExchangeRefusal (Replay ps ready a b) := do
  -- A later pair can depend on a projected read earlier in the prefix.
  -- Rule out the common no-projection case once for the entire script.
  let eligible := !ps.isEmpty && a.any fun u => match u.stmt with
    | .decl _ _ (.new (.prim (.globalRef "RegExp") []) [.str _])
    | .decl _ _ (.get (.prim (.globalRef _) []) (.str _)) => true
    | _ => false
  let rule (pre : List LinkedUnit) (x y : LinkedUnit) :
      Option (PLift (Step ps ready (pre ++ [x,y]) (pre ++ [y,x]))) :=
    lexical? ps ready pre x y <|> capture? ps ready pre x y <|>
      ((RegExpFactory.check? ps ready pre x y).map fun ⟨h⟩ => ⟨.exactRuns h⟩) <|>
      (if eligible then projectedPair? ps ready pre x y else none)
  let replay := ExactProjectedSwap.checkTraceWith (P := HostPromise.Worlds ps) (ready := ready)
    (Step := Step ps ready) Step.exactRuns Step.batch Step.single Step.constant Step.aliases Step.partner
    (fun cert => some ⟨Step.append cert⟩) rule
  let (_, ⟨trace⟩) ← replay a b plan
  return .raw trace

/-- Explicit scripts replay exactly the positions supplied by the caller. -/
def check (ps : List HostPromise) (ready : State World.probe) (a b : List LinkedUnit)
    (plan : Option (List Nat)) : Except ExactProjectedSwap.ExchangeRefusal (Replay ps ready a b) :=
  checkPlan ps ready a b (plan.map ExchangeScript.Plan.ofList)

end EsmSplit.Approaches.Operations.StableRead

end
