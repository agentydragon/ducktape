module

public import Operations.EffectBridge
public import Operations.KeptCrossing
public import Operations.Machine.Prefix
public import Operations.Machine.LiveBindings
public import Operations.Machine.PrivateReset

public section

namespace EsmSplit.Approaches.Operations.LinkedExchange

open CoreJS CoreJS.LinkedBehavior MachineExchange

private def compareAt? {ready pre a b} (start : MachinePrefix.PrefixBudget ready pre)
    (ab : MachinePrefix.PrefixBudget start.next [a,b]) (ba : MachinePrefix.PrefixBudget start.next [b,a]) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) := do
  let ⟨_, runs⟩ ← MachinePrefix.compareBudgets? (start.extend ab) (start.extend ba)
  return ⟨by
    intro w n initial linked mid ran
    obtain ⟨d,rfl⟩ := linked
    have same := runs w trivial d (n+2)
    rw [append, append, M.bind_apply, M.bind_apply, ran] at same
    exact same⟩

/-- Resolve both declarations on the linked cells. Check that their
inputs are initialized in the actual prefix and compare both machine
budgets. A successful prefix exposes the same pair obligation used by
the other linked steps. -/
def lexical? (ready : State World.probe) (pre : List LinkedUnit) :
    (a b : LinkedUnit) → Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b))
  | (i, .decl k x e, env), (j, .decl l y f, scope) => do
    let a : LinkedUnit := (i, .decl k x e, env)
    let b : LinkedUnit := (j, .decl l y f, scope)
    guard (k != .var && l != .var)
    let left ← EffectBridge.derive? a.stmt
    let right ← EffectBridge.derive? b.stmt
    let u ← SharedPrefix.resolve? env x e
    let v ← SharedPrefix.resolve? scope y f
    let _ ← EffectBridge.check? [left,right] 0 1 a b u.dest v.dest u.source.reads v.source.reads
    let start ← MachinePrefix.lexicalBudget? ready pre
    let ab ← start.continue? [a,b]
    let ba ← start.continue? [b,a]
    compareAt? start.toPrefixBudget ab.toPrefixBudget ba.toPrefixBudget
  | _, _ => none

/-- Both orders start in the same reached state. Only the two exchanged
rows are checked twice. Native iteration requires the dense placement proof. -/
def prefixPair? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit)
    (x : MachineLiveBindings.Evidence a := MachineLiveBindings.evidence a)
    (y : MachineLiveBindings.Evidence b := MachineLiveBindings.evidence b) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) := do
  let start ← MachinePrefix.prefixBudget? ready pre false
  let first ← x.ordinary false start.next
  let second ← y.ordinary false start.next
  let ab := MachinePrefix.pair first (← y.ordinary false first.next)
  let ba := MachinePrefix.pair second (← x.ordinary false second.next)
  compareAt? start ab ba

/-- Calls that initialize a binding require the retained-call or private
reset proof. For other rows, try local frame laws first. The full prefix
comparison can justify any remaining pair for which both orders have
the same completion threshold and final state. -/
def step? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) :=
  match a.stmt, b.stmt with
  | .decl .var _ .undef, .decl _ _ (.call ..)
  | .decl _ _ (.call ..), .decl .var _ .undef => do
    let ⟨pair⟩ ← MachinePrivateReset.pair? ready pre a b
    return ⟨by
      intro w n s start mid ran
      obtain ⟨d,rfl⟩ := start
      exact pair w d n mid ran⟩
  | .decl _ _ (.call ..), _
  | _, .decl _ _ (.call ..) => KeptCrossing.step? ready pre a b
  -- Discarded reads require the value and budget from the prefix
  -- scan. A residual read has no such evidence.
  | .expr (.var _), _ | _, .expr (.var _) => none
  | _, _ =>
    let x := MachineLiveBindings.evidence a
    let y := MachineLiveBindings.evidence b
    MachineLiveBindings.linkedStep? ready pre a b x y <|>
    lexical? ready pre a b <|>
    prefixPair? ready pre a b x y

end EsmSplit.Approaches.Operations.LinkedExchange
end
