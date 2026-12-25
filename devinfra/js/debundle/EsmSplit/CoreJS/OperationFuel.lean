module

public import EsmSplit.CoreJS.Approx

@[expose] public section

/-!
# CoreJS: runtime operations preserve the fuel order

A larger bound must preserve every result except exhaustion, including throws
and the state left by a call. Specialize `Approx` to a constant family to get
this order. The evaluator and both machine modes supply their own increasing
calls, constructors and continuations.
-/

namespace CoreJS

variable {W : World}

theorem M.le_refl {α : Type} (m : M W α) : m ⊑ m := fun _ => .inr rfl

theorem M.le_outOfFuel {α : Type} (m : M W α) : outOfFuel ⊑ m := fun _ => .inl rfl

theorem M.le_bind {α β : Type} {m m' : M W α} {f f' : α → M W β} (hm : m ⊑ m')
    (hf : ∀ a, f a ⊑ f' a) : (m >>= f) ⊑ (m' >>= f') :=
  (Approx.bind (G := fun _ => f') hm.approx (fun a => (hf a).approx)).le

theorem M.le_map {α β : Type} {m m' : M W α} (f : α → β) (hm : m ⊑ m') : (f <$> m) ⊑ (f <$> m') :=
  M.le_bind hm fun _ => M.le_refl _

theorem M.le_discard {α : Type} {m m' : M W α} (hm : m ⊑ m') : discard m ⊑ discard m' :=
  M.le_bind hm fun _ => M.le_refl _

/-- What a call does, compared for every callee, `this` and arguments. -/
def Call.le (call call' : Call W) : Prop :=
  ∀ f this args, call f this args ⊑ call' f this args

/-- One step of a comparison: the same computation on both sides, a sequence, or a case split. -/
syntax "mono_step" : tactic

macro_rules
  | `(tactic| mono_step) =>
    `(tactic|
      first
      | with_reducible exact M.le_refl _
      | with_reducible refine M.le_bind ?_ (fun _ => ?_)
      | with_reducible refine M.le_map _ ?_
      | with_reducible refine M.le_discard ?_
      | split)

theorem Call.le.approx {call call' : Call W} (h : Call.le call call') : Call.approx call fun _ => call' :=
  fun f this args => (h f this args).approx

section operations

variable {call call' : Call W} (h : Call.le call call')

include h

theorem getFrom_le (a : Addr) (base : Val) (k : PropertyKey) : getFrom call a base k ⊑ getFrom call' a base k :=
  (getFrom_approx h.approx a base k).le

theorem reflectedGetWith_le (args : List Val) :
    reflectedGetWith (fun run => run) call args ⊑ reflectedGetWith (fun run => run) call' args :=
  (reflectedGetWith_approx h.approx args).le

theorem reflectedSetWith_le (args : List Val) :
    reflectedSetWith (W := W) (m := M W) (fun run => run) call args ⊑
      reflectedSetWith (W := W) (m := M W) (fun run => run) call' args :=
  (reflectedSetWith_approx h.approx args).le

theorem copySpread_le (target : Addr) (excluded : List Name) (v : Val) :
    copySpread call target excluded v ⊑ copySpread call' target excluded v :=
  (copySpread_approx h.approx target excluded v).le

theorem getProp_le (base key : Val) : getProp call base key ⊑ getProp call' base key :=
  (getProp_approx h.approx base key).le

theorem getSuperProp_le (home : Option Addr) (receiver key : Val) :
    getSuperProp call home receiver key ⊑ getSuperProp call' home receiver key :=
  (getSuperProp_approx h.approx home receiver key).le

theorem setProp_le (base key v : Val) : setProp call base key v ⊑ setProp call' base key v :=
  (setProp_approx h.approx base key v).le

theorem prim_le (p : Prim) (args : List Val) : prim call p args ⊑ prim call' p args :=
  (prim_approx h.approx p args).le

theorem getRef_le (env : Env) (r : Ref) : getRef call env r ⊑ getRef call' env r :=
  (getRef_approx h.approx env r).le

theorem putRef_le (env : Env) (r : Ref) (v : Val) : putRef call env r v ⊑ putRef call' env r v :=
  (putRef_approx h.approx env r v).le

theorem perform_le {cons cons' : Val → List Val → M W Val} (hc : ∀ f args, cons f args ⊑ cons' f args)
    (code : Nat) (cells : List (Option Addr)) (req : Request) :
    perform call cons code cells req ⊑ perform call' cons' code cells req :=
  (perform_approx h.approx (cons' := fun _ => cons') (fun f args => (hc f args).approx) code cells req).le

theorem classParents_le (base : Val) : classParents call base ⊑ classParents call' base :=
  (classParents_approx h.approx base).le

theorem getIterator_le (v : Val) : getIterator call v ⊑ getIterator call' v :=
  (getIterator_approx h.approx v).le

theorem iteratorStep_le (cursor : IteratorCursor) (readValue : Bool) :
    iteratorStep call cursor readValue ⊑ iteratorStep call' cursor readValue :=
  (iteratorStep_approx h.approx cursor readValue).le

theorem iteratorClose_le {α : Type} (cursor : IteratorCursor) (completion : Except Val α) :
    iteratorClose call cursor completion ⊑ iteratorClose call' cursor completion :=
  (iteratorClose_approx h.approx cursor completion).le

theorem collectIterator_le {n m : Nat} (hFuel : n ≤ m) (cursor : IteratorCursor) :
    collectIterator call n cursor ⊑ collectIterator call' m cursor :=
  (collectIterator_approx h.approx (G := fun _ => m) ⟨0, fun _ _ => hFuel⟩ cursor).le

theorem iteratorValues_le {n m : Nat} (hFuel : n ≤ m) (source : Val) :
    iteratorValues n call source ⊑ iteratorValues m call' source :=
  (iteratorValues_approx h.approx (G := fun _ => m) ⟨0, fun _ _ => hFuel⟩ source).le

theorem applyBinary_le (op : BinOp) (x y : Val) :
    applyBinary call op x y ⊑ applyBinary call' op x y :=
  (applyBinary_approx h.approx op x y).le

end operations

theorem attempt_le {α : Type} {m m' : M W α} (h : m ⊑ m') : attempt m ⊑ attempt m' :=
  (Approx.attempt h.approx).le

theorem evalStaticInitializers_le {eval eval' : Expr → M W Val} (h : ∀ e, eval e ⊑ eval' e)
    (target : Addr) (plan : List (Option PropertyKey × Expr)) :
    evalStaticInitializers eval target plan ⊑ evalStaticInitializers eval' target plan :=
  (evalStaticInitializers_approx (eval' := fun _ => eval') (fun e => (h e).approx) target plan).le

theorem optionElim_le {α β : Type} (a : Option α) (fallback : M W β) {f f' : α → M W β}
    (h : ∀ x, f x ⊑ f' x) : a.elim fallback f ⊑ a.elim fallback f' := by
  cases a
  · exact M.le_refl _
  · exact h _

theorem AsyncPrefix.invokeBody_le {call call' : Call W} (calls : Call.le call call') (prototype : Addr)
    {body body' : Addr → M W (Option Val)} (h : ∀ promise, body promise ⊑ body' promise) :
    invokeBody call prototype body ⊑ invokeBody call' prototype body' :=
  (invokeBody_approx calls.approx prototype (fun p => (h p).approx)).le

theorem runAsyncBody_le {call call' : Call W} (calls : Call.le call call')
    {body body' : Env → List Stmt → M W Flow}
    (h : ∀ env stmts, body env stmts ⊑ body' env stmts) (promise : Addr) (env : Env) (stmts : List Stmt) :
    runAsyncBody call body promise env stmts ⊑ runAsyncBody call' body' promise env stmts :=
  (runAsyncBody_approx calls.approx (fun e ss => (h e ss).approx) promise env stmts).le

private theorem readProxyKeys_le {call call' : Call W} (h : Call.le call call')
    (source : Addr) (count index : Nat) :
    readProxyKeys call source count index ⊑ readProxyKeys call' source count index := by
  induction count generalizing index with
  | zero => exact M.le_refl _
  | succ count next =>
    simp only [readProxyKeys]
    repeat' first | exact getFrom_le h _ _ _ | exact next _ | mono_step

private theorem activeProxyKeys_le {call call' : Call W} (h : Call.le call call')
    (target : Addr) (result : Val) :
    activeProxyKeys call target result ⊑ activeProxyKeys call' target result := by
  unfold activeProxyKeys
  repeat' first | exact getFrom_le h _ _ _ | exact readProxyKeys_le h _ _ _ | mono_step

theorem withArgumentsTag_le {call call' : Call W} (h : Call.le call call')
    (callee this : Val) {fallback fallback' : M W Val} (regular : fallback ⊑ fallback') :
    withArgumentsTag call callee this fallback ⊑ withArgumentsTag call' callee this fallback' := by
  unfold withArgumentsTag
  split
  · refine M.le_bind (M.le_refl _) ?_
    intro result
    cases result with
    | none => exact regular
    | some a => exact M.le_bind (getFrom_le h a this _) fun _ => M.le_refl _
  · exact regular

theorem withKeyReflection_le {call call' : Call W} (h : Call.le call call')
    (callee target : Val) {fallback fallback' : M W Val} (regular : fallback ⊑ fallback') :
    withKeyReflection call callee target fallback ⊑ withKeyReflection call' callee target fallback' := by
  cases callee <;> simp only [withKeyReflection] <;> try exact regular
  split
  · refine M.le_bind (M.le_refl _) ?_
    intro slot
    cases slot with
    | none => exact regular
    | some proxy =>
      refine M.le_bind ?_ (fun _ => M.le_refl _)
      unfold proxyOwnKeys
      refine M.le_bind (getFrom_le h _ _ _) ?_
      intro trap
      split <;> first
        | exact M.le_refl _
        | exact M.le_bind (h _ _ _) (activeProxyKeys_le h _)
  · exact regular

end CoreJS

end
