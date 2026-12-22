module

public import EsmSplit.CoreJS.Machine.Frame.MachineArgumentFrame
import EsmSplit.CoreJS.StableIntrinsicDescriptor
import EsmSplit.CoreJS.Machine.MachineExpression

@[expose] public section

namespace CoreJS

private theorem inert_mapM {f : α → M w β} (hf : ∀ x, Inert (f x)) (xs : List α) :
    Inert (xs.mapM f) := by
  suffices ∀ acc, Inert (List.mapM.loop f xs acc) from this []
  induction xs with
  | nil => intro acc; exact inert_pure _
  | cons x xs ih =>
    intro acc
    exact inert_bind (hf x) (fun y => ih (y :: acc))

private theorem inert_checkOwnDataMethod (proto key expected why) :
    Inert (checkOwnDataMethod proto key expected why : M w _) := by
  unfold checkOwnDataMethod
  apply inert_bind (inert_getNonProxyObj _) fun _ => ?_
  split
  · split <;> first | exact inert_pure _ | exact inert_unknown _
  · exact inert_unknown _

private theorem inert_setEntries (input : Val) : Inert (primitiveSetEntries input : M w _) := by
  unfold primitiveSetEntries guardCollectionInput
  split
  · exact inert_pure _
  · apply inert_bind (inert_getNonProxyObj _) fun prototype => ?_
    split <;> dsimp only <;> try exact inert_unknown _
    split
    · apply inert_bind ?_ fun _ => inert_pure _
      unfold primitiveSetInput
      split
      · unfold readStringIterator
        exact inert_bind (inert_bind (inert_checkOwnDataMethod _ _ _ _) fun _ =>
          inert_bind (inert_checkOwnDataMethod _ _ _ _) fun _ => inert_pure _) fun _ => inert_pure _
      unfold readDenseArray readDenseArrayWith
      split <;> try exact inert_unknown _
      apply inert_bind (inert_lookupProp _ _) fun _ => ?_
      split <;> try exact inert_unknown _
      apply inert_bind ?_ fun _ => ?_
      · exact inert_checkOwnDataMethod _ _ _ _
      · apply inert_bind (inert_getNonProxyObj _) fun obj => ?_
        apply inert_bind (inert_lift _) fun indices => ?_
        apply inert_mapM
        intro index
        split
        · dsimp only
          split <;> first | exact inert_pure _ | exact inert_unknown _
        · apply inert_bind (inert_lookupProp _ _) fun _ => ?_
          split
          · dsimp only
            split <;> first | exact inert_pure _ | exact inert_unknown _
          · exact inert_unknown _
        · exact inert_unknown _
    · exact inert_unknown _

/-- At every machine budget the intrinsic Set constructor preserves the
existing heap, cells, output, region and host state, including on a guard
refusal. The argument values have already been evaluated. -/
theorem Machine.constructSet_keeps (fuel : Nat) (args : List Val) {base s : State w}
    (hb : Extends base s) :
    (Machine.construct fuel (.host "%Set%") (.host "%Set%") args s).Keeps base := by
  have allocated (o : Obj) {mid : State w} (h : Extends base mid) :
      ((Val.obj <$> alloc o : M w Val) mid).Keeps base :=
    keeps_bind (alloc_keeps o h) (fun _ _ _ ext => ext)
  cases fuel with
  | zero => trivial
  | succ n =>
    cases args with
    | nil => exact allocated (collectionObject .set) hb
    | cons input rest =>
      change (constructPrimitiveSet input s).Keeps base
      exact keeps_bind ((inert_setEntries input).keeps hb) (fun entries _ _ ext =>
        allocated { collectionObject .set with kind := .set (entries.map SetKey.prim) } ext)

/-- Run the argument expressions under the real intrinsic constructor frame.
The constructor starts in the state left by the operands. An operand raise
unwinds the frame without constructing; suspension retains the frame. -/
theorem Machine.setArgs_keeps {base : State w} (args : Machine.KeepsArgs base env es)
    (k : List Machine.Frame) (values : ∀ v, Machine.KeepsConfig base (.ret (.val v), k))
    (raised : ∀ err, Machine.KeepsConfig base (.raise err, k)) :
    Machine.KeepsConfig base (.args env es, .newArgs (.host "%Set%") :: k) := by
  apply args
  · intro vs n t ht
    cases n with
    | zero => trivial
    | succ n =>
      rw [Machine.run_newArgs]
      exact Machine.keeps_resumeValue n k (Machine.constructSet_keeps n vs ht) values raised
  · intro err n t ht
    cases n with
    | zero => trivial
    | succ n => exact raised err n t ht

/-- Consume the real ambient lookup and the newCallee transition before
entering the argument list. Budgets below this boundary cannot construct. -/
theorem Machine.globalSet_keeps {base : State w}
    (stable : w.StableRead (.binding "Set") (.identity "%Set%")) (args : Machine.KeepsArgs base env es) :
    Machine.KeepsOperand base env (.new (.prim (.globalRef "Set") []) es) := by
  intro k values raised n s ext
  match n with
  | 0 | 1 | 2 | 3 => trivial
  | m+4 =>
    have read := Machine.resumeValue (m := readObservedRef (.binding "Set"))
      (congrFun (stable.readObservedRef_eq_pure (by decide)) s) (.newCallee env es :: k) m
    change (((Machine.Next.over (.newCallee env es :: k) <$> Machine.guarded
      (do Machine.give (.val (← readObservedRef (.binding "Set"))))) >>= Machine.run m) s).Keeps base
    rw [read]
    cases m with
    | zero => trivial
    | succ j => exact Machine.setArgs_keeps args k values raised j s ext

end CoreJS

end
