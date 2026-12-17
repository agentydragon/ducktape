module

public import Operations.MachineSchedule
public import Operations.MachineSegments
public import EsmSplit.CoreJS.VisibleFrameCheck

public section

namespace EsmSplit.Approaches.Operations.PrivateThrow
open CoreJS CoreJS.LinkedBehavior

/-- The frame is indexed by the two exit states and the value they throw.
In particular its queued roots are those of these states. -/
inductive ExitFrame (v : Val) (s t : State w) : Prop where
  | intro (A : HeapNode → Prop) (frame : VisibleFrame A s t) (value : SafeVal A v)

def exitFrame? [DecidableEq w.σ] (allowed : HeapNode → Bool) (v : Val) (s t : State w) :
    Option (PLift (ExitFrame v s t)) := do
  let ⟨frame⟩ ← (VisibleFrame.check allowed [] [v] s t).toOption
  return ⟨_, frame.toVisibleFrame, frame.values v (by simp)⟩

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

inductive Rows (s : State w) : List LinkedUnit → List LinkedUnit → Prop where
  | swap {i j : Nat} {arg rhs : Expr} {name : Name} {v x : Val} {reader writer : Env}
      {c : Addr} {vs : List LinkedUnit}
      (thrown : arg.literalValue? = some v) (written : rhs.literalValue? = some x)
      (bound : writer.vars.lookup name = some c) (fresh : s.cellAt c = some ⟨none,false⟩)
      (frame : ExitFrame v {s with region := i+1} {s.assign c x with region := i+1})
      (target : MachineExchange.Ordered [(j,.decl .const name rhs,writer),(i,.throw arg,reader)] vs) :
      Rows s [(i,.throw arg,reader),(j,.decl .const name rhs,writer)] vs

structure Checked (pair : CheckedProbePair p q) : Prop where
  initial : pair.before.ready = pair.after.ready
  exports : SameExports p q
  rows : Rows pair.before.ready (unitsOf pair.before.linked) (unitsOf pair.after.linked)

/-- Check the two installed rows from the state at which they start. -/
def rows? [DecidableEq w.σ] (s : State w) : (us vs : List LinkedUnit) → Option (PLift (Rows s us vs))
  | [(i,.throw arg,reader),(j,.decl .const name rhs,writer)], vs => do
    let ⟨v,thrown⟩ ← arg.literalValue?.attach
    let ⟨x,written⟩ ← rhs.literalValue?.attach
    let ⟨c,bound⟩ ← (writer.vars.lookup name).attach
    if fresh : s.cellAt c = some ⟨none,false⟩ then
      let left := {s with region := i+1}
      let right := {s.assign c x with region := i+1}
      let ⟨frame⟩ ← exitFrame? (fun n => n.addr.region == globalObject.region) v left right <|>
        exitFrame? (fun n => n != .cell c) v left right
      let ⟨target⟩ ← (MachineExchange.checkOrdered
        [(j,.decl .const name rhs,writer),(i,.throw arg,reader)] vs).toOption
      return ⟨.swap thrown written bound fresh frame target⟩
    else none
  | _, _ => none

/-- Recognize only the checked single transposition on the full installed rows. -/
def check? (work : MachineFamily.Prepared p q) (steps : Option (List Nat)) :
    Option (PLift (Checked work.pair)) := do
  guard (steps == some [0])
  let ⟨initial⟩ ← work.initial
  let ⟨rows⟩ ← rows? work.pair.before.ready work.rows.before.full work.rows.after.full
  if exports : exportsMatchFrom work.pair.before work.pair.after then
    return ⟨initial, work.pair.sameExports exports,
      work.rows.before.all_eq.symm ▸ work.rows.after.all_eq.symm ▸ rows⟩
  else none

end EsmSplit.Approaches.Operations.PrivateThrow
end
