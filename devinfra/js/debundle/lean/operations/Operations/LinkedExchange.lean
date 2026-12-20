module

public import Operations.EffectBridge
public import Operations.KeptCrossing
public import Operations.Machine.Prefix
public import Operations.Machine.LiveBindings
public import Operations.Machine.PrivateReset
public import Operations.Machine.RegionExchange

public section

namespace EsmSplit.Approaches.Operations.LinkedExchange

open CoreJS CoreJS.LinkedBehavior MachineExchange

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
    let ab ← MachinePrefix.lexicalBudget? ready (pre ++ [a,b])
    let ba ← MachinePrefix.lexicalBudget? ready (pre ++ [b,a])
    let ⟨_, machine⟩ ← MachinePrefix.compareBudgets? ab.toPrefixBudget ba.toPrefixBudget
    return ⟨by
      intro w n initial start mid ran
      obtain ⟨d,rfl⟩ := start
      have same := machine w trivial d (n+2)
      rw [append, append, M.bind_apply, M.bind_apply, ran] at same
      exact same⟩
  | _, _ => none

/-- A taken write, discarded expression or caught call may cross another
row only if the complete prefixes agree, including heap, cells and
the first completing budget. -/
def prefixPair? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) := do
  -- Only the dense placement checker has the native iteration promise.
  let ⟨runs⟩ ← MachinePrefix.compare? ready (pre ++ [a,b]) (pre ++ [b,a]) false
  return ⟨by
    intro w n initial start mid ran
    obtain ⟨d,rfl⟩ := start
    have same := runs w d (n+2)
    rw [append, append, M.bind_apply, M.bind_apply, ran] at same
    exact same⟩

/-- Select one rule for the authored crossing. A reset opposite a call
needs isolation, not the ordinary writable-destination check. -/
def step? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) :=
  match a.stmt, b.stmt with
  | .ite (.bool true) (.expr (.assign (.var _) _)) _, .decl .const _ _
  | .decl .const _ _, .ite (.bool true) (.expr (.assign (.var _) _)) _
  | .decl _ _ (.obj _), .decl _ _ (.obj _)
  | .expr (.assignOp ..), .decl _ _ (.func _)
  | .decl _ _ (.func _), .expr (.assignOp ..)
  | .decl .const _ (.num _), .decl .const _ (.regexp _)
  | .decl .const _ (.regexp _), .decl .const _ (.num _)
  | .decl .const _ (.str _), .decl .let_ _ (.cls ..)
  | .decl .let_ _ (.cls ..), .decl .const _ (.str _)
  | .decl .const _ (.num _), .decl .const _ (.get ..)
  | .decl .const _ (.get ..), .decl .const _ (.num _)
  | .decl .var _ (.str _), .decl .var _ (.obj _)
  | .decl .var _ (.obj _), .decl .var _ (.str _)
  | .decl .const _ (.str _), .decl .const _ (.obj _)
  | .decl .const _ (.obj _), .decl .const _ (.str _)
  | .decl .const _ (.str _), .decl .const _ (.regexp _)
  | .decl .const _ (.regexp _), .decl .const _ (.str _)
  | .expr (.num _), .expr (.num _)
  | .expr (.num _), .decl .const _ _ | .decl .const _ _, .expr (.num _)
  | .expr (.call (.func _) []), _ | _, .expr (.call (.func _) [])
  | .expr (.arr _), _ | _, .expr (.arr _) => prefixPair? ready pre a b
  | .decl .var _ .undef, .decl _ _ (.call ..)
  | .decl _ _ (.call ..), .decl .var _ .undef => do
    let ⟨pair⟩ ← MachinePrivateReset.pair? ready pre a b
    return ⟨by
      intro w n s start mid ran
      obtain ⟨d,rfl⟩ := start
      exact pair w d n mid ran⟩
  | .decl _ _ (.call ..), _
  | _, .decl _ _ (.call ..) => KeptCrossing.step? ready pre a b
  | .decl _ _ (.func _), .decl .. | .decl .., .decl _ _ (.func _) =>
    prefixPair? ready pre a b
  | .decl .const _ (.num _), .decl .const _ (.obj _)
  | .decl .const _ (.obj _), .decl .const _ (.num _)
  | .decl .const _ (.obj _), .decl .const _ (.prim (.sparseArray _) _)
  | .decl .const _ (.prim (.sparseArray _) _), .decl .const _ (.obj _)
  | .decl .const _ (.obj _), .decl .const _ (.arr _)
  | .decl .const _ (.arr _), .decl .const _ (.obj _)
  | .decl .const _ (.arr _), .decl .const _ (.arr _)
  | .decl .const _ (.arr _), .decl .const _ (.num _)
  | .decl .const _ (.num _), .decl .const _ (.arr _) =>
    MachineRegionExchange.step? ready pre a b <|> prefixPair? ready pre a b
  | .decl _ _ (.arr _), _ | _, .decl _ _ (.arr _)
  | .decl _ _ (.prim (.sparseArray _) _), _
  | _, .decl _ _ (.prim (.sparseArray _) _) => MachineRegionExchange.step? ready pre a b
  | .decl .const _ (.binary ..), .decl .const _ (.binary ..)
  | .decl _ _ (.var _), .decl .. | .decl .., .decl _ _ (.var _) =>
    MachineLiveBindings.linkedStep? ready pre a b <|> prefixPair? ready pre a b
  | _, _ => MachineLiveBindings.linkedStep? ready pre a b <|> lexical? ready pre a b

end EsmSplit.Approaches.Operations.LinkedExchange
end
