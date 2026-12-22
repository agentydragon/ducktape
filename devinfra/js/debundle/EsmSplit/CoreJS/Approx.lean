module

public import EsmSplit.CoreJS.AsyncPrefix
public import EsmSplit.CoreJS.Iterator
public import EsmSplit.CoreJS.Runtime.EvaluatorOps

@[expose] public section

/-!
# CoreJS: a computation and a family that does the same for every large bound

`Approx m F`: wherever `m` finishes, `F k` finishes the same way for every large enough `k`. With a constant family
it is `m ⊑ m'` of `Fuel.lean` (`Approx.le`). Every runtime operation that takes a call keeps `Approx` when its
calls do (`Call.approx`), so the operations relate the evaluator's calls to the machine's (`MachineAdequacy.lean`)
as well as two bounds of the same evaluator (`Fuel.lean`).
-/

namespace CoreJS

variable {W : World}

/-- `r'` is `r`, unless `r` is out of fuel. -/
def Res.le {α : Type} (r r' : Res W α) : Prop :=
  r = .fuel ∨ r = r'

/-- `m'` does what `m` does, in every state where `m` finishes. -/
def M.le {α : Type} (m m' : M W α) : Prop :=
  ∀ s, (m s).le (m' s)

@[inherit_doc] scoped infix:50 " ⊑ " => M.le

/-- `F k` does what `m` does for every large enough `k`, in every state where `m` finishes. -/
def Approx {α : Type} (m : M W α) (F : Nat → M W α) : Prop :=
  ∀ s, m s = .fuel ∨ ∃ N, ∀ k, N ≤ k → F k s = m s

theorem Approx.refl {α : Type} (m : M W α) : Approx m fun _ => m := fun _ => .inr ⟨0, fun _ _ => rfl⟩

theorem Approx.outOfFuel {α : Type} (F : Nat → M W α) : Approx outOfFuel F := fun _ => .inl rfl

theorem Approx.bind {α β : Type} {m : M W α} {F : Nat → M W α} {f : α → M W β} {G : Nat → α → M W β}
    (hm : Approx m F) (hf : ∀ a, Approx (f a) fun k => G k a) : Approx (m >>= f) fun k => F k >>= G k := by
  intro s
  rcases hm s with h | ⟨N, hN⟩
  · left; rw [M.bind_apply, h]
  · rw [M.bind_apply]
    cases hs : m s with
    | ok a s' =>
      rcases hf a s' with h | ⟨N', hN'⟩
      · exact .inl h
      · refine .inr ⟨max N N', fun k hk => ?_⟩
        show (F k >>= G k) s = f a s'
        rw [M.bind_apply, hN k (by omega), hs]
        exact hN' k (by omega)
    | fuel => exact .inl rfl
    | _ =>
      refine .inr ⟨N, fun k hk => ?_⟩
      show (F k >>= G k) s = _
      rw [M.bind_apply, hN k hk, hs]

theorem Approx.map {α β : Type} {m : M W α} {F : Nat → M W α} (f : α → β) (hm : Approx m F) :
    Approx (f <$> m) fun k => f <$> F k :=
  Approx.bind hm fun _ => Approx.refl _

theorem Approx.discard {α : Type} {m : M W α} {F : Nat → M W α} (hm : Approx m F) :
    Approx (discard m) fun k => discard (F k) :=
  Approx.bind hm fun _ => Approx.refl _

theorem Approx.attempt {α : Type} {m : M W α} {F : Nat → M W α} (hm : Approx m F) :
    Approx (attempt m) fun k => attempt (F k) := by
  intro s
  rcases hm s with h | ⟨N, hN⟩
  · left; unfold CoreJS.attempt; rw [h]
  · cases hs : m s with
    | fuel => left; unfold CoreJS.attempt; rw [hs]
    | _ =>
      refine .inr ⟨N, fun k hk => ?_⟩
      show CoreJS.attempt (F k) s = CoreJS.attempt m s
      unfold CoreJS.attempt
      rw [hN k hk, hs]

/-- Two families that agree from some bound on. -/
theorem Approx.congr {α : Type} {m : M W α} {F F' : Nat → M W α} (hm : Approx m F)
    (same : ∃ N, ∀ k, N ≤ k → F k = F' k) : Approx m F' := by
  obtain ⟨N, hN⟩ := same
  intro s
  rcases hm s with h | ⟨N', hN'⟩
  · exact .inl h
  · refine .inr ⟨max N N', fun k hk => ?_⟩
    show F' k s = m s
    rw [← hN k (by omega)]
    exact hN' k (by omega)

theorem Approx.le {α : Type} {m m' : M W α} (h : Approx m fun _ => m') : m ⊑ m' := by
  intro s
  rcases h s with h | ⟨N, hN⟩
  · exact .inl h
  · exact .inr (hN N (Nat.le_refl N)).symm

theorem M.le.approx {α : Type} {m m' : M W α} (h : m ⊑ m') : Approx m fun _ => m' := by
  intro s
  rcases h s with h | h
  · exact .inl h
  · exact .inr ⟨0, fun _ _ => h.symm⟩

/-- What a call does, compared for every callee, `this` and arguments. -/
abbrev Call.approx (call : Call W) (F : Nat → Call W) : Prop :=
  ∀ f this args, Approx (call f this args) fun k => F k f this args

/-- One step of a comparison: the same computation on both sides, a sequence, or a case split. -/
syntax "approx_step" : tactic

macro_rules
  | `(tactic| approx_step) =>
    `(tactic|
      first
      | with_reducible exact Approx.refl _
      | with_reducible refine Approx.bind ?_ (fun _ => ?_)
      | with_reducible refine Approx.map _ ?_
      | with_reducible refine Approx.discard ?_
      | split)

section operations

variable {call : Call W} {F : Nat → Call W} (h : Call.approx call F)

include h

private theorem getOrdinaryFromWith_approx (a : Addr) (base : Val) (k : PropertyKey) :
    Approx (getOrdinaryFromWith (fun x => x) call a base k)
      fun n => getOrdinaryFromWith (fun x => x) (F n) a base k := by
  unfold getOrdinaryFromWith
  repeat' first | exact h _ _ _ | approx_step

omit h in
private theorem primitiveResult_approx (v : Val) {next : M W Val} {next' : Nat → M W Val}
    (hn : Approx next next') :
    Approx (primitiveResult v next) fun n => primitiveResult v (next' n) := by
  cases v <;> first | exact hn | exact Approx.refl _

private theorem ordinaryPrimitiveStep_approx (a : Addr) (name : String) {next : M W Val}
    {next' : Nat → M W Val} (hn : Approx next next') :
    Approx (ordinaryPrimitiveStep call a name next)
      fun n => ordinaryPrimitiveStep (F n) a name (next' n) := by
  unfold ordinaryPrimitiveStep
  refine Approx.bind (getOrdinaryFromWith_approx h a (.obj a) (.str name)) ?_
  intro method
  cases method <;> first
    | exact hn
    | exact Approx.bind (Approx.refl _) fun _ => by
        split
        · exact Approx.bind (h _ _ _) fun result => primitiveResult_approx result hn
        · exact hn
    | dsimp only; split <;> first | exact hn | exact Approx.refl _

private theorem defaultPrimitive_approx (v : Val) :
    Approx (defaultPrimitive call v) fun n => defaultPrimitive (F n) v := by
  cases v <;> try exact Approx.refl _
  case obj a =>
    unfold defaultPrimitive
    refine Approx.bind (getOrdinaryFromWith_approx h a (.obj a) (.symbol (.wellKnown .toPrimitive))) ?_
    intro hook
    have ordinaryToString := ordinaryPrimitiveStep_approx h a "toString" (Approx.refl conversionFailure)
    have ordinary := ordinaryPrimitiveStep_approx h a "valueOf" ordinaryToString
    cases hook <;> first
      | exact ordinary
      | exact Approx.refl _
      | exact Approx.bind (h _ _ _) fun result =>
          primitiveResult_approx result (Approx.refl conversionFailure)

theorem applyBinary_approx (op : BinOp) (x y : Val) :
    Approx (applyBinary call op x y) fun n => applyBinary (F n) op x y := by
  unfold applyBinary
  split
  · exact Approx.bind (defaultPrimitive_approx h x) fun _ =>
      Approx.bind (defaultPrimitive_approx h y) fun _ => Approx.refl _
  · exact Approx.refl _

/-- Compare a single dispatch, leaving both nested reads abstract. -/
private theorem getFromStep_approx {read : Addr → Val → PropertyKey → M W Val}
    {read' : Nat → Addr → Val → PropertyKey → M W Val}
    (reads : ∀ a base k, Approx (read a base k) fun n => read' n a base k) (a : Addr) (base : Val)
    (k : PropertyKey) :
    Approx (getFromStep (fun x => x) call read a base k) fun n => getFromStep (fun x => x) (F n) (read' n) a base k := by
  unfold getFromStep
  refine Approx.bind (Approx.refl _) ?_
  intro found
  cases found with
  | none => exact getOrdinaryFromWith_approx h a base k
  | some proxy =>
    refine Approx.bind (reads proxy.handler (.obj proxy.handler) (.str "get")) ?_
    intro trap
    have forward := reads proxy.target base k
    have check (result : Val) : Approx (proxyCheckGetWith (fun x => x) read proxy.target k result)
        fun n => proxyCheckGetWith (fun x => x) (read' n) proxy.target k result := by
      unfold proxyCheckGetWith
      refine Approx.bind (Approx.refl _) ?_
      intro slot
      cases slot with
      | none => exact Approx.refl _
      | some inner =>
        exact Approx.bind (reads inner.handler (.obj inner.handler) (.str "getOwnPropertyDescriptor"))
          (fun _ => Approx.refl _)
    have trapped := Approx.bind (h trap (.obj proxy.handler) [.obj proxy.target, k.val, base]) check
    cases trap <;> first | exact forward | exact trapped

private theorem getFromWithFuel_approx (depth : Nat) (a : Addr) (base : Val) (k : PropertyKey) :
    Approx (getFromWithFuel (fun x => x) call depth a base k)
      fun n => getFromWithFuel (fun x => x) (F n) depth a base k := by
  induction depth generalizing a base k with
  | zero =>
    unfold getFromWithFuel
    refine Approx.bind (Approx.refl _) ?_
    intro found
    cases found with
    | none => exact getOrdinaryFromWith_approx h a base k
    | some _ => exact Approx.refl _
  | succ depth ih => exact getFromStep_approx h ih a base k

theorem getFrom_approx (a : Addr) (base : Val) (k : PropertyKey) :
    Approx (getFrom call a base k) fun n => getFrom (F n) a base k :=
  getFromWithFuel_approx h proxyGetDispatchLimit a base k

theorem reflectedGetWith_approx (args : List Val) :
    Approx (reflectedGetWith (fun run => run) call args) fun n => reflectedGetWith (fun run => run) (F n) args := by
  unfold reflectedGetWith
  cases args with
  | nil => exact Approx.refl _
  | cons target rest =>
    cases target with
    | obj a =>
      let keyValue := (Val.obj a :: rest)[1]?.getD .undef
      let receiver := (Val.obj a :: rest)[2]?.getD (.obj a)
      change Approx (toKey keyValue >>= fun key => getFromWith (fun run => run) call a receiver key)
        fun n => toKey keyValue >>= fun key => getFromWith (fun run => run) (F n) a receiver key
      refine Approx.bind (Approx.refl _) fun key => ?_
      exact getFrom_approx h a receiver key
    | _ => exact Approx.refl _

theorem copySpreadKeys_approx (target source : Addr) (keys : List PropertyKey) :
    Approx (copySpreadKeys call target source keys) fun n => copySpreadKeys (F n) target source keys := by
  induction keys with
  | nil => exact Approx.refl _
  | cons key rest ih =>
    unfold copySpreadKeys
    repeat'
      first
      | exact ih
      | exact getFrom_approx h _ _ _
      | approx_step

theorem copySpread_approx (target : Addr) (excluded : List Name) (v : Val) :
    Approx (copySpread call target excluded v) fun n => copySpread (F n) target excluded v := by
  cases v <;> unfold copySpread <;>
    repeat'
      first
      | exact copySpreadKeys_approx h _ _ _
      | approx_step

theorem protoProp_approx (owner : String) (names : List String) (base : Val) (k : PropertyKey) :
    Approx (protoProp call owner names base k) fun n => protoProp (F n) owner names base k := by
  rcases k with _ | (_ | _ | _) <;> simp only [protoProp, protoPropWith] <;> try split
  all_goals
    first
    | exact Approx.refl _
    | exact getFrom_approx h _ _ _

theorem getProp_approx (base key : Val) :
    Approx (getProp call base key) fun n => getProp (F n) base key := by
  unfold getProp getPropWith
  repeat'
    first
    | exact getFrom_approx h _ _ _
    | exact protoProp_approx h _ _ _ _
    | approx_step

theorem getSuperProp_approx (home : Option Addr) (receiver key : Val) :
    Approx (getSuperProp call home receiver key) fun n => getSuperProp (F n) home receiver key := by
  cases home with
  | none => exact Approx.refl _
  | some a =>
    unfold getSuperProp
    refine Approx.bind (Approx.refl _) fun key => Approx.bind (Approx.refl _) fun obj => ?_
    cases obj.proto <;> simp only []
    · exact Approx.refl _
    · exact getFrom_approx h _ _ key

theorem setFrom_approx (a : Addr) (receiver : Val) (k : PropertyKey) (v : Val) :
    Approx (setFrom call a receiver k v) fun n => setFrom (F n) a receiver k v := by
  unfold setFrom ordinarySetOutcome
  repeat' approx_step
  exact h _ _ _

theorem setFromResult_approx (a : Addr) (receiver : Val) (k : PropertyKey) (v : Val) :
    Approx (setFromResult call a receiver k v) fun n => setFromResult (F n) a receiver k v := by
  unfold setFromResult ordinarySetOutcome
  repeat' approx_step
  exact h _ _ _

theorem ordinarySetOutcome_approx (a : Addr) (receiver : Val) (key : PropertyKey) (value : Val) :
    Approx (ordinarySetOutcome call a receiver key value) fun n => ordinarySetOutcome (F n) a receiver key value := by
  unfold ordinarySetOutcome
  repeat'
    first
    | exact h _ _ _
    | approx_step

private theorem setOnReceiverWithOutcome_approx (receiver : Val) (key : PropertyKey) (value : Val) :
    Approx (setOnReceiverWithOutcome call receiver key value)
      fun n => setOnReceiverWithOutcome (F n) receiver key value := by
  unfold setOnReceiverWithOutcome ordinarySetWithOwnDescriptorReceiver
  repeat'
    first
    | exact getFrom_approx h _ _ _
    | approx_step

private theorem ordinarySetWithOutcome_approx (a : Addr) (receiver : Val) (key : PropertyKey) (value : Val) :
    Approx (ordinarySetWithOutcome call a receiver key value)
      fun n => ordinarySetWithOutcome (F n) a receiver key value := by
  unfold ordinarySetWithOutcome
  repeat'
    first
    | exact h _ _ _
    | exact setOnReceiverWithOutcome_approx h _ _ _
    | approx_step

private theorem setFromWithOutcomeFuel_approx {fuel : Nat} (a : Addr) (receiver : Val) (key : PropertyKey)
    (value : Val) :
    Approx (setFromWithOutcomeFuel fuel call a receiver key value)
      fun n => setFromWithOutcomeFuel fuel (F n) a receiver key value := by
  induction fuel generalizing a receiver key value with
  | zero =>
    unfold setFromWithOutcomeFuel
    repeat'
      first
      | exact ordinarySetOutcome_approx h _ _ _ _
      | exact ordinarySetWithOutcome_approx h _ _ _ _
      | approx_step
  | succ fuel ih =>
    unfold setFromWithOutcomeFuel
    repeat'
      first
      | exact getFrom_approx h _ _ _
      | exact ih _ _ _ _
      | exact ordinarySetOutcome_approx h _ _ _ _
      | exact ordinarySetWithOutcome_approx h _ _ _ _
      | exact h _ _ _
      | approx_step

theorem setFromWithOutcome_approx (a : Addr) (receiver : Val) (key : PropertyKey) (value : Val) :
    Approx (setFromWithOutcome call a receiver key value) fun n => setFromWithOutcome (F n) a receiver key value := by
  simpa [setFromWithOutcome] using
    (setFromWithOutcomeFuel_approx (fuel := proxySetDispatchLimit) h a receiver key value)

theorem setFromWithResult_approx (a : Addr) (receiver : Val) (key : PropertyKey) (value : Val) :
    Approx (setFromWithResult call a receiver key value) fun n => setFromWithResult (F n) a receiver key value := by
  unfold setFromWithResult
  exact Approx.bind (setFromWithOutcome_approx h a receiver key value) fun _ => Approx.refl _

private theorem setFromWithFuel_approx {fuel : Nat} (a : Addr) (receiver : Val) (key : PropertyKey) (value : Val) :
    Approx (setFromWithFuel fuel call a receiver key value) fun n => setFromWithFuel fuel (F n) a receiver key value := by
  unfold setFromWithFuel
  exact Approx.bind (setFromWithOutcomeFuel_approx h a receiver key value) fun _ => Approx.refl _

theorem setFromWith_approx (a : Addr) (receiver : Val) (key : PropertyKey) (value : Val) :
    Approx (setFromWith call a receiver key value) fun n => setFromWith (F n) a receiver key value := by
  simpa [setFromWith] using (setFromWithFuel_approx (fuel := proxySetDispatchLimit) h a receiver key value)

theorem reflectedSetWith_approx (args : List Val) :
    Approx (reflectedSetWith (W := W) (m := M W) (fun run => run) call args)
      fun n => reflectedSetWith (W := W) (m := M W) (fun run => run) (F n) args := by
  unfold reflectedSetWith
  cases args with
  | nil => exact Approx.refl _
  | cons target rest =>
    cases target with
    | obj a =>
      let keyValue := (Val.obj a :: rest)[1]?.getD .undef
      let receiver := (Val.obj a :: rest)[3]?.getD (.obj a)
      let value := (Val.obj a :: rest)[2]?.getD .undef
      change Approx (toKey keyValue >>= fun key =>
          (fun result => Val.bool result) <$> setFromWithResult call a receiver key value)
        fun n => toKey keyValue >>= fun key =>
          (fun result => Val.bool result) <$> setFromWithResult (F n) a receiver key value
      exact Approx.bind (Approx.refl _) fun key =>
        Approx.map (fun result => Val.bool result) (setFromWithResult_approx h a receiver key value)
    | _ => exact Approx.refl _

theorem setProp_approx (base key v : Val) :
    Approx (setProp call base key v) fun n => setProp (F n) base key v := by
  unfold setProp
  repeat'
    first
    | exact setFromWith_approx h _ _ _ _
    | approx_step

theorem toDesc_approx (v : Val) : Approx (toDesc call v) fun n => toDesc (F n) v := by
  unfold toDesc
  repeat'
    first
    | exact getProp_approx h _ _
    | approx_step

private theorem collectDefineProperties_approx (source : Val) (keys : List PropertyKey) :
    Approx (collectDefineProperties call source keys) fun n => collectDefineProperties (F n) source keys := by
  induction keys with
  | nil => exact Approx.refl _
  | cons key rest ih =>
    unfold collectDefineProperties
    repeat'
      first
      | exact ih
      | exact getProp_approx h _ _
      | exact toDesc_approx h _
      | approx_step

private theorem objectDefineProperties_approx (args : List Val) :
    Approx (objectDefineProperties call args) fun n => objectDefineProperties (F n) args := by
  unfold objectDefineProperties
  repeat'
    first
    | exact collectDefineProperties_approx h _ _
    | approx_step

theorem regexpFlags_approx (v : Val) (keys : List (String × String)) :
    Approx (regexpFlags call v keys) fun n => regexpFlags (F n) v keys := by
  induction keys with
  | nil => exact Approx.refl _
  | cons pair rest ih =>
    rcases pair with ⟨k, flag⟩
    unfold regexpFlags
    repeat'
      first
      | exact ih
      | exact getProp_approx h _ _
      | approx_step

theorem ordinaryInstance_approx (value ctor : Val) :
    Approx (ordinaryInstance call value ctor) fun n => ordinaryInstance (F n) value ctor := by
  cases value <;> unfold ordinaryInstance <;>
    repeat'
      first
      | exact getProp_approx h _ _
      | approx_step

theorem instanceOf_approx (value ctor : Val) :
    Approx (instanceOf call value ctor) fun n => instanceOf (F n) value ctor := by
  unfold instanceOf
  repeat'
    first
    | exact ordinaryInstance_approx h _ _
    | exact getProp_approx h _ _
    | exact h _ _ _
    | approx_step

theorem privateSlot_approx (op : PrivateOp) (table receiver value setter : Val) :
    Approx (privateSlot call op table receiver value setter)
      fun n => privateSlot (F n) op table receiver value setter := by
  unfold privateSlot
  repeat'
    first
    | exact h _ _ _
    | approx_step

theorem stringSplit_approx (receiver separator limit : Val) :
    Approx (stringSplit call receiver separator limit) fun n => stringSplit (F n) receiver separator limit := by
  cases receiver <;> cases separator <;> simp only [stringSplit] <;>
    repeat'
      first
      | exact getProp_approx h _ _
      | exact h _ _ _
      | approx_step

theorem concatSpreadable_approx (value : Val) :
    Approx (concatSpreadable call value) fun n => concatSpreadable (F n) value := by
  cases value <;> simp only [concatSpreadable] <;>
    repeat'
      first
      | exact getProp_approx h _ _
      | approx_step

theorem prim_approx (p : Prim) (args : List Val) : Approx (prim call p args) fun n => prim (F n) p args := by
  unfold prim
  repeat'
    first
    | exact privateSlot_approx h _ _ _ _ _
    | exact stringSplit_approx h _ _ _
    | exact instanceOf_approx h _ _
    | exact concatSpreadable_approx h _
    | exact objectDefineProperties_approx h args
    | unfold defineProperty
    | exact h _ _ _
    | exact toDesc_approx h _
    | exact regexpFlags_approx h _ _
    | unfold readRegExp
    | approx_step

theorem AsyncPrefix.resolveObject_approx (promise source : Addr) :
    Approx (resolveObject call promise source) fun n => resolveObject (F n) promise source := by
  unfold resolveObject
  refine Approx.bind (Approx.attempt ?_) ?_
  · split
    · exact Approx.refl _
    · exact getFrom_approx h _ _ _
  · intro observed
    cases observed with
    | error => exact Approx.refl _
    | ok => exact Approx.bind (prim_approx h _ _) fun _ => Approx.refl _

theorem AsyncPrefix.complete_approx (promise : Addr) (result : Except Val Val) :
    Approx (complete call promise result) fun n => complete (F n) promise result := by
  cases result with
  | error => exact Approx.refl _
  | ok v => cases v <;> first | exact Approx.refl _ | exact resolveObject_approx h _ _

theorem awaitedPromise_approx (value : Val) :
    Approx (awaitedPromise call value) fun n => awaitedPromise (F n) value := by
  unfold awaitedPromise
  cases value <;> try exact Approx.refl _
  refine Approx.bind (Approx.refl _) fun obj => ?_
  split
  · exact Approx.bind (getFrom_approx h _ _ _) fun _ => Approx.refl _
  · exact Approx.bind (Approx.refl _) fun _ =>
      Approx.bind (AsyncPrefix.resolveObject_approx h _ _) fun _ => Approx.refl _

omit h in
theorem invokeBody_approx {call : Call W} {F : Nat → Call W} (calls : Call.approx call F)
    (prototype : Addr) {body : Addr → M W (Option Val)} {body' : Nat → Addr → M W (Option Val)}
    (h : ∀ promise, Approx (body promise) fun k => body' k promise) :
    Approx (AsyncPrefix.invokeBody call prototype body) fun k => AsyncPrefix.invokeBody (F k) prototype (body' k) := by
  unfold AsyncPrefix.invokeBody
  exact Approx.bind (Approx.refl _) fun promise =>
    Approx.bind (Approx.attempt (h promise)) fun
      | .ok none => Approx.refl _
      | .ok (some value) => AsyncPrefix.complete_approx calls promise (.ok value)
      | .error _ => Approx.refl _

omit h in
theorem runAsyncBody_approx {call : Call W} {F : Nat → Call W} (calls : Call.approx call F)
    {body : Env → List Stmt → M W Flow} {body' : Nat → Env → List Stmt → M W Flow}
    (h : ∀ env stmts, Approx (body env stmts) fun k => body' k env stmts) (promise : Addr) (env : Env)
    (stmts : List Stmt) :
    Approx (runAsyncBody call body promise env stmts) fun k => runAsyncBody (F k) (body' k) promise env stmts := by
  unfold runAsyncBody
  split
  · exact Approx.bind (h _ _) fun _ => Approx.refl _
  · refine Approx.bind (h _ _) fun flow => ?_
    cases flow <;> try exact Approx.refl _
    refine Approx.bind (Approx.refl _) fun value => ?_
    unfold awaitValue
    exact Approx.bind (Approx.bind (awaitedPromise_approx calls value) fun _ => Approx.refl _) fun _ => Approx.refl _

theorem getRef_approx (env : Env) (r : Ref) : Approx (getRef call env r) fun n => getRef (F n) env r := by
  cases r with
  | superProp home parent receiver key =>
    cases parent with
    | none => exact Approx.refl _
    | some parent => exact Approx.bind (Approx.refl _) fun k => getFrom_approx h _ _ k
  | _ =>
    first
    | exact Approx.refl _
    | exact getProp_approx h _ _

theorem putRef_approx (env : Env) (r : Ref) (v : Val) :
    Approx (putRef call env r v) fun n => putRef (F n) env r v := by
  cases r with
  | superProp home parent receiver key =>
    refine Approx.bind (Approx.refl _) fun obj => ?_
    split
    · exact Approx.refl _
    · cases parent with
      | none => exact Approx.refl _
      | some parent => exact Approx.bind (Approx.refl _) fun k => setFromWith_approx h _ _ k _
  | _ =>
    first
    | exact Approx.refl _
    | exact setProp_approx h _ _ _

theorem perform_approx {cons : Val → List Val → M W Val} {cons' : Nat → Val → List Val → M W Val}
    (hc : ∀ f args, Approx (cons f args) fun n => cons' n f args) (code : Nat) (cells : List (Option Addr))
    (req : Request) : Approx (perform call cons code cells req) fun n => perform (F n) (cons' n) code cells req := by
  cases req <;> unfold perform <;> dsimp only <;>
    repeat'
      first
      | exact getProp_approx h _ _
      | exact setProp_approx h _ _ _
      | exact prim_approx h _ _
      | exact (h _ _ _)
      | exact (hc _ _)
      | approx_step
      | exact Approx.refl _

theorem classParents_approx (base : Val) : Approx (classParents call base) fun n => classParents (F n) base := by
  cases base <;> simp only [classParents, classParentsNonNull] <;>
    repeat'
      first
      | exact getProp_approx h _ _
      | approx_step

theorem getIterator_approx (v : Val) : Approx (getIterator call v) fun n => getIterator (F n) v := by
  unfold getIterator
  repeat'
    first
    | exact getProp_approx h _ _
    | exact h _ _ _
    | approx_step

theorem iteratorStep_approx (cursor : IteratorCursor) (readValue : Bool) :
    Approx (iteratorStep call cursor readValue) fun n => iteratorStep (F n) cursor readValue := by
  cases cursor <;> simp only [iteratorStep] <;>
    repeat'
      first
      | exact getProp_approx h _ _
      | exact h _ _ _
      | approx_step

theorem callIteratorReturn_approx (cursor : IteratorCursor) :
    Approx (callIteratorReturn call cursor) fun n => callIteratorReturn (F n) cursor := by
  cases cursor <;> simp only [callIteratorReturn] <;>
    repeat'
      first
      | exact getProp_approx h _ _
      | exact h _ _ _
      | approx_step

theorem iteratorClose_approx {α : Type} (cursor : IteratorCursor) (completion : Except Val α) :
    Approx (iteratorClose call cursor completion) fun n => iteratorClose (F n) cursor completion := by
  unfold iteratorClose
  exact Approx.bind (Approx.attempt (callIteratorReturn_approx h cursor)) (fun _ => Approx.refl _)

/-- `collectIterator`, whose own bound `G n` is eventually at least `fuel`. -/
theorem collectIterator_approx {fuel : Nat} {G : Nat → Nat} (hG : ∃ N, ∀ n, N ≤ n → fuel ≤ G n)
    (cursor : IteratorCursor) :
    Approx (collectIterator call fuel cursor) fun n => collectIterator (F n) (G n) cursor := by
  induction fuel generalizing G cursor with
  | zero => exact Approx.outOfFuel _
  | succ fuel ih =>
    obtain ⟨N, hN⟩ := hG
    refine Approx.congr (F := fun n => collectIterator (F n) (G n - 1 + 1) cursor) ?_
      ⟨N, fun n hn => by rw [Nat.sub_add_cancel (by have := hN n hn; omega)]⟩
    simp only [collectIterator]
    refine Approx.bind (iteratorStep_approx h cursor true) fun step => ?_
    cases step with
    | none => exact Approx.refl _
    | some next => exact Approx.map _ (ih ⟨N, fun n hn => by have := hN n hn; omega⟩ next.2)

theorem iteratorValues_approx {fuel : Nat} {G : Nat → Nat} (hG : ∃ N, ∀ n, N ≤ n → fuel ≤ G n) (source : Val) :
    Approx (iteratorValues fuel call source) fun n => iteratorValues (G n) (F n) source :=
  Approx.bind (getIterator_approx h source) (collectIterator_approx h hG)

end operations

theorem evalStaticInitializers_approx {eval : Expr → M W Val} {eval' : Nat → Expr → M W Val}
    (h : ∀ e, Approx (eval e) fun n => eval' n e) (target : Addr) (plan : List (Option PropertyKey × Expr)) :
    Approx (evalStaticInitializers eval target plan) fun n => evalStaticInitializers (eval' n) target plan := by
  induction plan with
  | nil => exact Approx.refl _
  | cons step rest ih =>
    rcases step with ⟨key, init⟩
    exact Approx.bind (h init) fun _ => Approx.bind (Approx.refl _) fun _ => ih

end CoreJS

end
