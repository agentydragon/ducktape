module

public import EsmSplit.CoreJS.Frame
public import EsmSplit.CoreJS.HostPromise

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

private theorem inert_checkIteratorMethod (proto key expected) :
    Inert (checkIteratorMethod proto key expected : M w _) := by
  unfold checkIteratorMethod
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
        exact inert_bind (inert_bind (inert_checkIteratorMethod _ _ _) fun _ =>
          inert_bind (inert_checkIteratorMethod _ _ _) fun _ => inert_pure _) fun _ => inert_pure _
      unfold readDenseArray readDenseArrayWith
      split <;> try exact inert_unknown _
      apply inert_bind (inert_lookupProp _ _) fun _ => ?_
      split <;> try exact inert_unknown _
      apply inert_bind ?_ fun _ => ?_
      · unfold checkArrayIteratorNext
        apply inert_bind (inert_getNonProxyObj _) fun _ => ?_
        split
        · split <;> first | exact inert_pure _ | exact inert_unknown _
        · exact inert_unknown _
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

/-- Successful construction with the actual intrinsic only reads the input,
iterator and adder descriptors and allocates a fresh Set. A failed guard can
still stop the constructor. -/
theorem intrinsicSet_extends {w : World} {n : Nat} {env : Env} {args : List Expr} {s t : State w}
    (stable : (HostPromise.unreplacedCollection .set).Satisfied w)
    (inputs : ∀ m vs mid, evalArgs m env args s = .ok vs mid → Extends s mid)
    (run : evalExpr n env (.new (.prim (.globalRef "Set") []) args) s = .ok v t) : Extends s t := by
  match n with
  | 0 | 1 | 2 => cases run
  | n + 3 =>
    change ((readObservedRef (.binding "Set") >>= fun ctor => evalArgs (n + 2) env args >>=
      fun vs => constructTarget (n + 2) ctor ctor vs) s) = _ at run
    change w.StableRead (.binding "Set") (.identity "%Set%") at stable
    rw [stable.readObservedRef_eq_pure (by decide), pure_bind] at run
    obtain ⟨vs, mid, arguments, made⟩ := bind_ok run
    have before := inputs _ _ _ arguments
    have allocated (o : Obj) (made : ((Val.obj <$> alloc o) : M w Val) mid = .ok v t) :
        Extends s t := by
      obtain ⟨a, final, allocates, returns⟩ := bind_ok (m := alloc o) (f := fun a => pure (Val.obj a)) made
      cases returns
      exact before.trans (alloc_ok allocates).2
    cases vs with
    | nil => exact allocated (collectionObject .set) made
    | cons input rest =>
      change constructPrimitiveSet input mid = _ at made
      obtain ⟨entries, readState, read, allocates⟩ := bind_ok (m := primitiveSetEntries input)
        (f := fun entries => Val.obj <$> alloc { collectionObject .set with kind := .set (entries.map SetKey.prim) }) made
      rw [(inert_setEntries input).ok read] at allocates
      exact allocated _ allocates

end CoreJS

end
