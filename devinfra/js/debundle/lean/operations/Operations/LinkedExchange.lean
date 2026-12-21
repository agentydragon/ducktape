module

public import Operations.EffectBridge
public import Operations.KeptCrossing
public import Operations.Machine.Prefix
public import Operations.Machine.LiveBindings
public import Operations.Machine.PrivateReset

public section

namespace EsmSplit.Approaches.Operations.LinkedExchange

open CoreJS CoreJS.LinkedBehavior MachineExchange MachineLiveBindings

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

/-- A checkpoint retains established facts, and derives execution budgets
only if a pair needs them. Both orders extend the same reached state. -/
structure Checkpoint (ready : State World.probe) (pre : List LinkedUnit) where
  cut : LinkedCut ready pre
  ordinary : Thunk (Option (MachinePrefix.PrefixBudget ready pre))
  lexical : Thunk (Option (MachinePrefix.LexicalBudget ready pre))

def checkpoint {ready pre} (cut : LinkedCut ready pre) : Checkpoint ready pre :=
  ⟨cut, Thunk.mk fun _ => MachinePrefix.prefixBudget? ready pre false,
    Thunk.mk fun _ => MachinePrefix.lexicalBudget? ready pre⟩

def Checkpoint.extend {ready pre} (base : Checkpoint ready pre) (us : List LinkedUnit)
    (path : Analysis base.cut.facts us) : Checkpoint ready (pre ++ us) :=
  ⟨base.cut.extend us path, Thunk.mk fun _ => do
    let start ← base.ordinary.get
    return start.extend (← MachinePrefix.prefixBudget? start.next us false),
   Thunk.mk fun _ => do
    let start ← base.lexical.get
    start.extend? us⟩

/-- Resolve both declarations on the linked cells. Check that their
inputs are initialized in the actual prefix and compare both machine
budgets. A successful prefix exposes the same pair obligation used by
the other linked steps. -/
private def lexicalAt? {ready pre} (base : Checkpoint ready pre) :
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
    let start ← base.lexical.get
    let ab ← start.continue? [a,b]
    let ba ← start.continue? [b,a]
    compareAt? start.toPrefixBudget ab.toPrefixBudget ba.toPrefixBudget
  | _, _ => none

def lexical? (ready : State World.probe) (pre : List LinkedUnit) :=
  lexicalAt? (checkpoint (linkedCut ready pre))

def prefixPair? {ready pre} (base : Checkpoint ready pre) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) := do
  let start ← base.ordinary.get
  let first ← MachinePrefix.ordinary? false start.next a
  let second ← MachinePrefix.ordinary? false start.next b
  let ab := MachinePrefix.pair first (← MachinePrefix.ordinary? false first.next b)
  let ba := MachinePrefix.pair second (← MachinePrefix.ordinary? false second.next a)
  compareAt? start ab ba

private def reset? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) := do
  let ⟨pair⟩ ← MachinePrivateReset.pair? ready pre a b
  return ⟨by
    intro w n s start mid ran
    obtain ⟨d,rfl⟩ := start
    exact pair w d n mid ran⟩

/-- Calls need a proof protecting captured cells; discarded reads require
the value and threshold from the completed prefix. Neither can be justified
by merely comparing the ordinary rows at the residual cut. -/
private inductive Requirement where
  | frame | completed | ordinary

private def requirement : Stmt → Requirement
  | .decl _ _ (.call ..) => .frame
  | .expr (.var _) => .completed
  | _ => .ordinary

def stepAt? {ready pre} (base : Checkpoint ready pre) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) :=
  match requirement a.stmt, requirement b.stmt with
  | .frame, _ | _, .frame => reset? ready pre a b <|> KeptCrossing.step? ready pre a b
  | .completed, _ | _, .completed => none
  | .ordinary, .ordinary =>
    linkedAt? base.cut a b <|> lexicalAt? base a b <|> prefixPair? base a b

def step? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :=
  stepAt? (checkpoint (linkedCut ready pre)) a b

end EsmSplit.Approaches.Operations.LinkedExchange
end
