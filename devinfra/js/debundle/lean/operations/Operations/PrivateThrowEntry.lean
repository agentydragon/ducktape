module

public import Operations.Machine.Segments
public import EsmSplit.CoreJS.CheckpointRoots
import EsmSplit.CoreJS.Equivalence.StateMatch

public section

namespace EsmSplit.Approaches.Operations.PrivateThrow
open CoreJS CoreJS.LinkedBehavior

/-- The frame is indexed by the two exit states and the value they throw.
In particular its queued roots are those of these states. -/
inductive ExitFrame (v : Val) (s t : State w) : Prop where
  | intro (A : HeapNode → Prop) (frame : VisibleFrame A s t) (value : SafeVal A v)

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

/-- The two exits differ only by a write to the linked destination. General
reached states must supply their actual queued roots and callback errors. -/
def rowsWith? (s : State w) (us vs : List LinkedUnit) (visible : Addr → HeapNode → Bool)
    (roots? : (allowed : HeapNode → Bool) → Option (PLift (CheckpointRoots (fun n => allowed n) s))) : Option (PLift (Rows s us vs)) :=
  match us with
  | [(i,.throw arg,reader),(j,.decl .const name rhs,writer)] => do
    let ⟨v,thrown⟩ ← arg.literalValue?.attach
    let ⟨x,written⟩ ← rhs.literalValue?.attach
    let ⟨c,bound⟩ ← (writer.vars.lookup name).attach
    if fresh : s.cellAt c = some ⟨none,false⟩ then
      let left := {s with region := i+1}
      let frame? (allowed : HeapNode → Bool) : Option (PLift (ExitFrame v left (left.assign c x))) := do
        guard (allowed (.obj globalObject) && (s.objAt globalObject).isSome)
        let .isFalse away := (inferInstance : Decidable (allowed (.cell c) = true)) | none
        let .isTrue safe := (inferInstance : Decidable (v.nodes.all allowed = true)) | none
        let ⟨roots⟩ ← roots? allowed
        let .isTrue closed := (inferInstance : Decidable (accessOk s [] allowed = true)) | none
        have pending : CheckpointRoots (fun n => allowed n) left := ⟨roots.queued, roots.errors⟩
        return ⟨_, pending.visible ((accessOk_sound closed).withRegion (i+1)) away x,
          List.all_eq_true.mp safe⟩
      let ⟨frame⟩ ← frame? (visible c)
      let ⟨target⟩ ← (MachineExchange.checkOrdered
        [(j,.decl .const name rhs,writer),(i,.throw arg,reader)] vs).toOption
      return ⟨.swap thrown written bound fresh frame target⟩
    else none
  | _ => none

/-- The entry has no queued work. A single frame containing the global
region suffices for a primitive throw and a fresh local binding. -/
def entry? (pair : CheckedProbePair p q) (steps : Option (List Nat)) : Option (PLift (Checked pair)) := do
  guard (steps == some [0])
  let ⟨initial⟩ ← StateMatch.probe pair.before.ready pair.after.ready
  have entry := (Res.ok.inj (pair.before.equation.symm.trans
    (link_from_probe pair.before World.probe []))).2
  let ⟨rows⟩ ← rowsWith? pair.before.ready (unitsOf pair.before.linked) (unitsOf pair.after.linked)
    (fun _ n => n.addr.region == globalObject.region)
    (fun _ => some ⟨by rw [entry]; constructor <;> simp [linkState]⟩)
  if exports : exportsMatchFrom pair.before pair.after then
    return ⟨initial, pair.sameExports exports, rows⟩
  else none

end EsmSplit.Approaches.Operations.PrivateThrow
end
