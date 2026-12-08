import EsmSplit.CoreJS.HostPromise
import EsmSplit.CoreJS.ReadyCompletion

/-! A base class with literal or intrinsic iterator method keys allocates in
its own region. Its methods run only when called. The existing Symbol binding
promise discharges the ambient read and ECMAScript fixes the iterator key. -/

namespace CoreJS

variable {W : World}

private def iteratorExpr : Expr :=
  .get (.prim (.globalRef "Symbol") []) (.str "iterator")

private abbrev StableSymbol (w : World) :=
  w.StableRead (.binding "Symbol") (.identity IntrinsicName.symbol)

private theorem evalIterator (stable : StableSymbol W) (n : Nat) (env : Env) :
    evalExpr (W := W) (n + 3) env iteratorExpr = pure (.wellKnownSymbol .iterator) := by
  change (readObservedRef (.binding "Symbol") >>= fun base =>
    getProp (callFn _) base (.str "iterator") : M W Val) = _
  rw [stable.readObservedRef_eq_pure (by decide), pure_bind]
  funext s
  change ((toKey (.str "iterator") >>= fun k =>
    match k with
    | .str name => hostMember IntrinsicName.symbol name
    | _ => unknown s!"a symbol property of host value %Symbol%") : M W Val) s = _
  rw [M.bind_apply, toKey_literal (name := "iterator") (by decide)]
  change hostMember IntrinsicName.symbol "iterator" s = _
  have notMethod : ((hostNamespaces.lookup IntrinsicName.symbol).getD []).contains "iterator" = false := by decide
  have notObserved : observedHostProperty IntrinsicName.symbol "iterator" = false := by
    have differentPrefix : IntrinsicName.symbol.startsWith "window." = false :=
      String.startsWith_string_eq_false_iff.mpr (by decide)
    unfold observedHostProperty
    rw [differentPrefix]
    decide
  have iterator : WellKnownSymbol.ofMember? "iterator" = some .iterator := by decide
  simp only [hostMember, notMethod, notObserved, Bool.false_eq_true, ↓reduceIte, beq_self_eq_true,
    symbolMember, iterator]
  rfl

private inductive MethodKey (static : Bool) : Expr → PropertyKey → Prop where
  | literal {text : JSString} {name : String} : text.toString? = some name →
      (static = true → name ≠ "prototype") → MethodKey static (.str text) (.str name)
  | iterator : MethodKey static iteratorExpr (.wellKnownSymbol .iterator)

private def methodKey? (static : Bool) : (e : Expr) → Option ((key : PropertyKey) ×' MethodKey static e key)
  | .str text => do
    match h : text.toString? with
    | none => none
    | some name =>
      if allowed : static = true → name ≠ "prototype" then
        some ⟨.str name, .literal h allowed⟩
      else none
  | .get (.prim (.globalRef "Symbol") []) (.str key) =>
    if h : key = "iterator" then
      some ⟨.wellKnownSymbol .iterator, by rw [h]; exact MethodKey.iterator⟩
    else none
  | _ => none

private def validMembers : List ClassMember → Bool
  | [] => true
  | .method s k _ :: ms | .getter s k _ :: ms | .setter s k _ :: ms =>
    (methodKey? s k).isSome && validMembers ms
  | _ :: _ => false

private theorem validMembers_noFields {ms : List ClassMember} (h : validMembers ms = true) :
    fieldInits ms = [] ∧ ∀ keys, staticInitializers ms keys = [] := by
  induction ms with
  | nil => exact ⟨rfl, fun _ => rfl⟩
  | cons m ms ih =>
    cases m <;> simp only [validMembers, Bool.and_eq_true, Bool.false_eq_true] at h
    all_goals simpa only [fieldInits, staticInitializers] using ih h.2

private def keyFuel : Expr → Nat
  | .str _ => 1
  | _ => 3

private theorem MethodKey.eval (stable : StableSymbol W) {static e key}
    (proof : MethodKey static e key) (n : Nat) (env : Env) :
    (evalExpr n env e >>= toKey : M W PropertyKey) =
      if keyFuel e ≤ n then pure key else outOfFuel := by
  cases proof with
  | literal h _ =>
    cases n with
    | zero => rfl
    | succ n =>
      rw [ite_eq_left (by simp [keyFuel])]
      funext s
      exact toKey_literal h s
  | iterator =>
    match n with
    | 0 | 1 | 2 => rfl
    | n + 3 =>
      rw [evalIterator stable, pure_bind, ite_eq_left (by simp [keyFuel, iteratorExpr])]
      rfl

private theorem MethodKey.total (stable : StableSymbol W) {static e key}
    (proof : MethodKey static e key) {n : Nat} (hn : 3 ≤ n) (env : Env) :
    (evalExpr n env e >>= toKey : M W PropertyKey) = pure key := by
  rw [proof.eval stable, ite_eq_left]
  cases proof <;> simp [keyFuel, iteratorExpr] <;> omega

private theorem MethodKey.allowed {static e key} (proof : MethodKey static e key) :
    (static = true → key ≠ .str "prototype") ∧
      ((∃ name, key = .str name) ∨ ∃ sym, key = .wellKnownSymbol sym) := by
  cases proof with
  | literal _ allowed => exact ⟨fun h eq => allowed h (PropertyKey.str.inj eq), Or.inl ⟨_, rfl⟩⟩
  | iterator => exact ⟨by simp, Or.inr ⟨.iterator, rfl⟩⟩

private theorem local_members (stable : StableSymbol W) (env : Env) (proto c : Addr)
    (r : Nat) {R : Addr → Prop} (hp : proto.region = r) (hc : c.region = r) :
    ∀ n ms, validMembers ms = true →
      Local r R (evalMembers n env proto c ms : M W (List (Bool × PropertyKey))) := by
  intro n
  induction n with
  | zero => intro ms _; exact local_outOfFuel
  | succ n ih =>
    intro ms hm
    cases ms with
    | nil => exact local_pure _
    | cons m ms =>
      cases m <;> simp only [validMembers, Bool.and_eq_true, Bool.false_eq_true] at hm
      all_goals
        rename_i static e f
        obtain ⟨⟨key, proof⟩, _⟩ := Option.isSome_iff_exists.mp hm.1
        have lk : Local r R (evalExpr n env e >>= toKey : M W PropertyKey) := by
          rw [proof.eval stable]
          split
          · exact local_pure _
          · exact local_outOfFuel
        unfold evalMembers
        dsimp only
        rw [← bind_assoc (evalExpr n env e) toKey]
        refine lk.bind' fun k => ?_
        refine (local_makeClassMethod env _ k _ f).bind' fun v => ?_
        refine (local_defineOwn ?_ k _).bind' fun _ => ?_
        · cases static <;> assumption
        · exact (ih ms hm.2).bind' fun _ => local_pure _

private theorem classInitializer_local (stable : StableSymbol W) {name self ctor ms}
    (hm : validMembers ms = true) (r fuel : Nat) (env : Env) :
    Local r (fun _ => False) (evalExpr fuel env (.cls name self ctor ms) : M W Val) := by
  cases fuel with
  | zero => exact local_outOfFuel
  | succ n =>
    unfold evalExpr
    have noFields := (validMembers_noFields hm).1
    have noStatic := (validMembers_noFields hm).2
    simp only [buildBaseClass, noFields, List.zip_nil_right, List.filterMap_nil, noStatic, evalStaticInitializers]
    refine (local_selfScope env self name.spelling).bind fun env1 ⟨s1, s1', hr1, h1⟩ => ?_
    refine (local_alloc _).bind fun proto ⟨s2, s2', hr2, h2⟩ => ?_
    have hp : proto.region = r := (alloc_region h2).trans hr2
    refine (local_alloc _).bind fun c ⟨s3, s3', hr3, h3⟩ => ?_
    have hc : c.region = r := (alloc_region h3).trans hr3
    refine (local_initializeObj hp _).bind' fun _ => ?_
    refine (local_members stable env1 proto c r hp hc n ms hm).bind' fun _ => ?_
    refine (local_modifyObj hc _).bind' fun _ => ?_
    refine Local.bind' ?_ fun _ => (local_pure ()).bind' fun _ => local_pure _
    unfold initSelf
    split
    · rename_i hself
      rw [hself] at h1
      obtain ⟨cell, hl, hr⟩ := selfScope_lookup h1
      exact local_initVar (fun cell' hl' => by rw [hl] at hl'; cases hl'; exact hr.trans hr1) _
    · exact local_pure _

private theorem total_method {proto c : Addr} {base : State W}
    (env : Env) (home : Addr) (key : PropertyKey) (affix : String) (f : Func)
    (allowed : (∃ name, key = .str name) ∨ ∃ sym, key = .wellKnownSymbol sym) :
    TotalR (fun s => ClassInv proto c [] s ∧ Extends base s) (fun v => ∃ a, v = .obj a)
      (makeClassMethod env home key affix f) := by
  intro s ⟨inv, keep⟩
  obtain ⟨v, t, run, inv', value⟩ := total_makeClassMethod env home key affix f allowed s inv
  have keeps := makeClassMethod_keeps env home key affix f keep
  rw [run] at keeps
  exact ⟨v, t, run, ⟨inv', keeps⟩, value⟩

private theorem total_define {proto c : Addr} {base : State W}
    (hp : base.objAt proto = none) (hc : base.objAt c = none)
    (static : Bool) (key : PropertyKey) (d : Desc)
    (allowed : static = true → key ≠ .str "prototype")
    (configurable : d.configurable = some true) (plain : d.plain = true) :
    Total (fun s => ClassInv proto c [] s ∧ Extends base s)
      (defineOwn (if static then c else proto) key d) := by
  intro s ⟨inv, keep⟩
  obtain ⟨u, t, run, inv', _⟩ := total_classDefine static key allowed (by simp) d configurable plain s inv
  have keeps := defineOwn_keeps (if static then c else proto) key d keep (by cases static <;> assumption)
  rw [run] at keeps
  exact ⟨u, t, run, ⟨inv', keeps⟩, trivial⟩

private theorem total_members (stable : StableSymbol W) (env : Env) (proto c : Addr)
    {base : State W} (hp : base.objAt proto = none) (hc : base.objAt c = none) :
    ∀ n ms, validMembers ms = true → ms.length + 3 ≤ n →
      Total (fun s => ClassInv proto c [] s ∧ Extends base s)
        (evalMembers n env proto c ms : M W (List (Bool × PropertyKey))) := by
  intro n
  induction n with
  | zero => intro ms hm fuel; omega
  | succ n ih =>
    intro ms hm fuel
    cases ms with
    | nil => exact total_pure _ _
    | cons m ms =>
      have enough : 3 ≤ n := by simp only [List.length_cons] at fuel; omega
      have tailFuel : ms.length + 3 ≤ n := by simp only [List.length_cons] at fuel; omega
      cases m <;> simp only [validMembers, Bool.and_eq_true, Bool.false_eq_true] at hm
      all_goals
        rename_i static e f
        obtain ⟨⟨key, proof⟩, _⟩ := Option.isSome_iff_exists.mp hm.1
        unfold evalMembers
        dsimp only
        rw [← bind_assoc (evalExpr n env e) toKey, proof.total stable enough env, pure_bind]
        refine (total_method env _ key _ f proof.allowed.2).bind fun v value => ?_
        obtain ⟨a, rfl⟩ := value
        refine (total_define hp hc static key _ proof.allowed.1 rfl
          (by simp [Desc.plain, Val.plain])).bind fun _ _ => ?_
        simp only [pure_bind, Option.toList_none, List.nil_append]
        exact (ih ms hm.2 tailFuel).bind fun keys _ => total_pure _ keys

private theorem classInitializer_completes (stable : StableSymbol W) {name self ctor ms}
    (hm : validMembers ms = true) (env : Env) (fuel : Nat) (enough : ms.length + 4 ≤ fuel)
    (s : State W) (hs : Sized s) :
    ∃ v t, evalExpr fuel env (.cls name self ctor ms) s = .ok v t ∧ Sized t ∧ Extends s t := by
  obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 1 := ⟨fuel - 1, by omega⟩
  unfold evalExpr
  have noFields := (validMembers_noFields hm).1
  have noStatic := (validMembers_noFields hm).2
  simp only [buildBaseClass, noFields, List.zip_nil_right, List.filterMap_nil, noStatic, evalStaticInitializers]
  refine ok_bind ((total_selfScope env self name.spelling).run hs) fun env1 s1 run1 hs1 => ?_
  have keep1 := selfScope_keeps env self name.spelling (Extends.refl s)
  rw [run1] at keep1
  refine ok_bind ((total_alloc _).run hs1.1) fun proto s2 run2 hs2 => ?_
  have freshP := keep1.fresh (alloc_ok run2).1
  have keep2 := keep1.trans (alloc_ok run2).2
  refine ok_bind ((total_alloc _).run hs2.1) fun c s3 run3 hs3 => ?_
  have freshC := keep2.fresh (alloc_ok run3).1
  have keep3 := keep2.trans (alloc_ok run3).2
  have protoAt := alloc_objAt run2
  have cAt := alloc_objAt run3
  have distinct : proto ≠ c := by
    intro eq
    rw [eq, (alloc_ok run3).1] at protoAt
    cases protoAt
  refine ok_bind ((total_initializeObj _ _).run hs3.1) fun u4 s4 run4 hs4 => ?_
  have current : proto.region = s3.region :=
    (alloc_region run2).trans ((alloc_ok run2).2.region.symm.trans (alloc_ok run3).2.region.symm)
  simp only [initializeObj, current, ↓reduceIte] at run4
  have cAt' : s4.objAt c = s3.objAt c := by
    cases run4
    exact objAt_modify s3 proto _ c distinct.symm
  rw [cAt] at cAt'
  have protoRegion : proto.region ≠ 0 := alloc_region run2 ▸ hs1.1.2.2
  have cRegion : c.region ≠ 0 := alloc_region run3 ▸ hs2.1.2.2
  have inv : ClassInv proto c [] s4 := by
    refine ⟨hs4.1, distinct,
      ⟨_, modifyObj_self ((alloc_ok run3).2.objs _ _ protoAt) run4, rfl, rfl, rfl, protoRegion, ?_⟩,
      ⟨_, cAt', rfl, rfl, rfl, cRegion, ?_⟩, ⟨_, cAt', rfl, rfl, rfl, cRegion, by simp⟩⟩
    · simp [Property.configurable, Property.plain, Val.plain]
    · cases name <;> simp [DisplayName.property, Property.configurable, Property.plain, Val.plain]
  have keep4 : Extends s s4 := by
    change (Res.ok u4 s4).Keeps s
    rw [← run4]
    exact modifyObj_keeps proto _ keep3 freshP
  refine ok_bind ((total_members stable env1 proto c freshP freshC n ms hm (by omega)).run
    ⟨inv, keep4⟩) fun _ s5 _ hs5 => ?_
  refine ok_bind ((total_modifyObj _ _).run hs5.1.1.1) fun u6 s6 run6 hs6 => ?_
  have keep6 : Extends s s6 := by
    change (Res.ok u6 s6).Keeps s
    rw [← run6]
    exact modifyObj_keeps c _ hs5.1.2 freshC
  refine ok_bind ((total_initSelf hs1.2 _).run hs6.1) fun _ s7 run7 hs7 => ?_
  have keep7 := initSelf_keeps (.obj c) run1 (Extends.refl s) keep6
  rw [run7] at keep7
  exact ⟨.obj c, s7, rfl, hs7.1, keep7⟩

/-- A class with just literal and ambient iterator keys, under the existing
promise that keeps the intrinsic Symbol binding stable. -/
def classInitializer? (promises : List HostPromise) (e : Expr) :
    Option (PLift ((∀ w, HostPromise.Worlds promises w → ∀ r fuel env,
      Local r (fun _ => False) (evalExpr (W := w) fuel env e)) ∧
      ∃ bound, ∀ w, HostPromise.Worlds promises w → ∀ fuel env (s : State w), bound ≤ fuel → Sized s →
        ∃ v t, evalExpr fuel env e s = .ok v t ∧ Sized t ∧ Extends s t)) :=
  match e with
  | .cls _ _ _ ms =>
    if h : validMembers ms = true ∧ HostPromise.intrinsic .unreplacedSymbol ∈ HostPromise.closure promises then
      some ⟨fun _ hw => classInitializer_local ((HostPromise.closure_worlds hw _ h.2).1) h.1,
        ms.length + 4, fun _ hw fuel env s enough hs =>
          classInitializer_completes ((HostPromise.closure_worlds hw _ h.2).1) h.1 env fuel enough s hs⟩
    else none
  | _ => none

end CoreJS
