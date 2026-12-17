module

public import EsmSplit.CoreJS.AllocatingInitializer
public import EsmSplit.CoreJS.ScopeKernel
public import EsmSplit.CoreJS.StableIntrinsic

@[expose] public section

namespace CoreJS.FreezeInitializer

/-- A successful native freeze returns its argument. The same heap address is
now nonextensible and carries exactly the frozen descriptors, in key order. -/
theorem frozen_object {s t : State w} {a : Addr} {o : Obj} (before : s.objAt a = some o)
    (ran : objectFreeze (.obj a) s = .ok result t) :
    result = .obj a ∧ t.objAt a = some o.freeze := by
  cases ordinary : o.proxy with
  | some p => simp [objectFreeze, M.bind_apply, getNonProxyObj, before, ordinary, unknown] at ran
  | none =>
    simp only [objectFreeze, M.bind_apply, getNonProxyObj, before, ordinary, Option.isSome_none, Bool.false_eq_true, ↓reduceIte] at ran
    split at ran
    · cases ran
    split at ran
    · cases ran
    obtain ⟨u, _, wrote, returned⟩ := bind_ok ran
    cases returned
    cases u
    exact ⟨rfl, Obj.withWrite_freeze o ▸ modifyObj_self before (writeObj_ok wrote).2⟩

private def expression (ps : List PropDef) : Expr :=
  .callMethod (.prim (.globalRef "Object") []) (.str "freeze") [.obj ps]

/-- An object literal cannot install a host-dependent descriptor, even
when a later member overwrites an earlier key. -/
private def Known (ps : List (PropertyKey × Property)) : Prop :=
  ∀ entry ∈ ps, entry.2 ≠ .unobserved

private theorem Known.set {ps key p} (known : Known ps) (hp : p ≠ Property.unobserved) :
    Known (setOwn ps key p) := by
  intro entry member
  unfold setOwn at member
  split at member
  · obtain ⟨⟨k, q⟩, old, rfl⟩ := List.mem_map.mp member
    dsimp
    split
    · exact hp
    · exact known _ old
  · rcases List.mem_append.mp member with old | new
    · exact known _ old
    · obtain rfl := List.mem_singleton.mp new
      exact hp

private theorem createData_keepsBrand {s t : State w} {a : Addr} {o : Obj}
    (found : s.objAt a = some o) (known : Known o.props) (ran : createData a key value s = .ok () t) :
    ∃ next, t.objAt a = some next ∧ next.integerView = o.integerView ∧ next.proxy = o.proxy ∧ Known next.props := by
  unfold createData at ran
  cases ordinary : o.proxy with
  | some p => simp [defineOwn, defineOwnWith, M.bind_apply, getNonProxyObj, found, ordinary, unknown] at ran
  | none =>
    simp only [defineOwn, defineOwnWith, M.bind_apply, getNonProxyObj, found, ordinary, Option.isSome_none, Bool.false_eq_true, ↓reduceIte] at ran
    split at ran
    · cases ran
    split at ran
    · cases ran
    split at ran
    · cases ran
    obtain ⟨result, mid, lifted, rest⟩ := bind_ok ran
    have same := lift_ok_state lifted
    subst mid
    cases result with
    | none => cases rest
    | some p =>
      have hp : p ≠ .unobserved := by
        rintro rfl
        cases prev : o.props.lookup key with
        | none => rw [prev] at lifted; cases lifted
        | some prop =>
          cases prop with
          | unobserved => rw [prev] at lifted; cases lifted
          | data _ _ _ c | accessor _ _ _ c | named _ _ _ c =>
            cases c <;> rw [prev] at lifted <;> cases lifted
      refine ⟨_, modifyObj_self found (writeObj_ok rest).2, by simp, by simp [ordinary], ?_⟩
      rw [Obj.withWrite_props]
      simp only [defineOwnProps]
      split
      · exact (known.set hp).set (by simp)
      · exact known.set hp

private theorem literalProps_keepBrand (n : Nat) (ps : List PropDef) {env : Env}
    {s t : State w} {a : Addr} {o : Obj} (found : s.objAt a = some o)
    (known : Known o.props) (allocated : allocOnlyProps ps = true) (ran : evalProps n env a ps s = .ok () t) :
    ∃ next, t.objAt a = some next ∧ next.integerView = o.integerView ∧ next.proxy = o.proxy ∧ Known next.props := by
  induction n generalizing ps s o with
  | zero => cases ran
  | succ n ih =>
    cases ps with
    | nil => cases ran; exact ⟨o, found, rfl, rfl, known⟩
    | cons p ps =>
      cases p with
      | init key value =>
        simp only [allocOnlyProps, Bool.and_eq_true] at allocated
        change ((do
          let kv ← evalExpr n env key
          let name ← toKey kv
          let vv ← evalExpr n env value
          createData a name vv
          evalProps n env a ps) : M w Unit) s = .ok () t at ran
        obtain ⟨_, t1, h1, tail1⟩ := bind_ok ran
        obtain ⟨_, t2, h2, tail2⟩ := bind_ok tail1
        obtain ⟨_, t3, h3, tail3⟩ := bind_ok tail2
        obtain ⟨_, t4, h4, tail4⟩ := bind_ok tail3
        have keep1 := allocOnly_extends (W := w) (env := env) (s := s) (fuel := n)
          (Expr.allocOnly_of_propertyKey allocated.1.1)
        have keep3 := allocOnly_extends (W := w) (env := env) (s := t2) (fuel := n) allocated.1.2
        rw [h1] at keep1
        rw [h3] at keep3
        have eq := lift_ok_state h2
        subst t2
        obtain ⟨o4, at4, kept⟩ := createData_keepsBrand (keep3.objs _ _ (keep1.objs _ _ found)) known h4
        obtain ⟨next, atNext, still⟩ := ih ps at4 kept.2.2 allocated.2 tail4
        exact ⟨next, atNext, still.1.trans kept.1, still.2.1.trans kept.2.1, still.2.2⟩
      | method key f =>
        cases key <;> simp only [allocOnlyProps, Bool.false_eq_true] at allocated
        rename_i key
        change ((do
          let kv ← evalExpr n env (.str key)
          let name ← toKey kv
          let vv ← makeClassMethod env a name "" f
          createData a name vv
          evalProps n env a ps) : M w Unit) s = .ok () t at ran
        obtain ⟨_, t1, h1, tail1⟩ := bind_ok ran
        obtain ⟨name, t2, h2, tail2⟩ := bind_ok tail1
        obtain ⟨_, t3, h3, tail3⟩ := bind_ok tail2
        obtain ⟨_, t4, h4, tail4⟩ := bind_ok tail3
        have keep1 := allocOnly_extends (W := w) (env := env) (s := s) (fuel := n)
          (e := .str key) rfl
        have keep3 := makeClassMethod_keeps env a name "" f (Extends.refl t2)
        rw [h1] at keep1
        rw [h3] at keep3
        have eq := lift_ok_state h2
        subst t2
        obtain ⟨o4, at4, kept⟩ := createData_keepsBrand (keep3.objs _ _ (keep1.objs _ _ found)) known h4
        obtain ⟨next, atNext, still⟩ := ih ps at4 kept.2.2 allocated tail4
        exact ⟨next, atNext, still.1.trans kept.1, still.2.1.trans kept.2.1, still.2.2⟩
      | getter | setter | spread | proto => simp [allocOnlyProps] at allocated

/-- A successful allocation-only literal returns the fresh ordinary object it constructed. -/
private theorem literal_address {s t : State w} {ps : List PropDef}
    (only : allocOnlyProps ps = true) (h : evalExpr n env (.obj ps) s = .ok v t) :
    ∃ a o, v = .obj a ∧ a.region = s.region ∧ s.objAt a = none ∧
      t.objAt a = some o ∧ o.integerView = none ∧ o.proxy = none ∧ o.hasUnobserved = false := by
  cases n with
  | zero => cases h
  | succ n =>
    obtain ⟨a, mid, allocated, rest⟩ := bind_ok h
    obtain ⟨_, _, props, returned⟩ := bind_ok rest
    cases returned
    obtain ⟨o, found, ordinary, noProxy, known⟩ :=
      literalProps_keepBrand n ps (alloc_objAt allocated) (by simp [Known]) only props
    refine ⟨a, o, rfl, alloc_region allocated, (alloc_ok allocated).1, found, ordinary, noProxy, ?_⟩
    apply List.any_eq_false.mpr
    rintro ⟨k, p⟩ member
    have hp := known _ member
    cases p <;> simp at hp ⊢

private theorem eval (env : Env) (ps : List PropDef)
    (stable : StableIntrinsic.objectFreeze.Satisfied w) (n : Nat) :
    evalExpr (W := w) (n + 3) env (expression ps) =
      (evalExpr (n + 1) env (.obj ps) >>= objectFreeze) := by
  change
    (readObservedRef (.binding "Object") >>= fun base =>
      getProp (callFn (n + 2)) base (.str "freeze") >>= fun callee =>
        evalArgs (n + 2) env [.obj ps] >>= fun args => callFn (n + 2) callee base args : M w Val) = _
  have binding : (readObservedRef (.binding "Object") : M w Val) = pure (.host IntrinsicName.object) :=
    stable.1.readObservedRef_eq_pure (by decide)
  rw [binding, pure_bind]
  change (hostMember StableIntrinsic.objectFreeze.binding.identity.handle StableIntrinsic.objectFreeze.property.key >>= fun callee =>
    evalArgs (n + 2) env [.obj ps] >>= fun args => callFn (n + 2) callee (.host IntrinsicName.object) args : M w Val) = _
  have route : StableIntrinsic.objectFreeze.dispatched = true := by
    have prefixNe : IntrinsicName.object.startsWith "window." = false :=
      String.startsWith_string_eq_false_iff.mpr (by decide)
    simp [StableIntrinsic.dispatched, StableIntrinsic.objectFreeze, IntrinsicIdentity.object, observedHostProperty, prefixNe]
  rw [StableIntrinsic.member_ok stable route (by decide), pure_bind]
  simp only [evalArgs, Expr.argument, Bool.false_eq_true, ↓reduceIte, pure_bind, bind_assoc]
  apply M.bind_congr_ok
  intro s v t evaluated
  obtain ⟨a, _, _, rest⟩ := bind_ok evaluated
  obtain ⟨_, _, _, returned⟩ := bind_ok rest
  cases returned
  rfl

private theorem checked {ps : List PropDef} {promises : List HostPromise}
    (promised : .intrinsic .objectFreeze ∈ HostPromise.closure promises)
    (total : (Expr.obj ps).total = true) (allocates : (Expr.obj ps).allocOnly = true)
    (reads : (Expr.obj ps).readsNow = []) (keys : (Expr.obj ps).keyReads = []) :
    AllocatingInitializer promises (expression ps) := by
  constructor
  · intro w hw r fuel env
    match fuel with
    | 0 | 1 | 2 => exact local_outOfFuel
    | n + 3 =>
      rw [eval env ps (HostPromise.closure_worlds hw _ promised)]
      refine ((allocOnly_local r (fun _ => False) (n + 1)).1 env _ allocates (by simp [Within, reads])).bind ?_
      rintro v ⟨s, t, hr, evaluated⟩
      obtain ⟨a, o, rfl, owned, _, found, ordinary, noProxy, observed⟩ := literal_address allocates evaluated
      have stable : Local r (fun _ => False) (getNonProxyObj a : M w Obj) :=
        local_getNonProxyObj (owned.trans hr)
      unfold objectFreeze
      apply stable.bind
      rintro current ⟨start, finish, _, inspected⟩
      -- The local continuation also allows arbitrary shapes of the same object.
      -- Either it refuses, or it freezes only this region.
      split
      · exact local_unknown _
      split
      · exact local_unknown _
      · exact (local_writeObj (owned.trans hr) _).bind' fun _ => local_pure _
  · refine ⟨(Expr.obj ps).need + 3, fun w hw fuel env s enough sized => ?_⟩
    obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 3 := ⟨fuel - 3, by omega⟩
    rw [eval env ps (HostPromise.closure_worlds hw _ promised)]
    obtain ⟨_, mid, evaluated, midSized⟩ := (total_completes (n + 1)).1 env _ s total allocates (by omega)
      sized (by simp [Initialized, reads]) (by simp [Keyed, keys])
    obtain ⟨a, o, rfl, region, fresh, found, ordinary, noProxy, observed⟩ := literal_address allocates evaluated
    have nonzero : a.region ≠ 0 := region ▸ sized.2.2
    have keep := allocOnly_extends (W := w) (env := env) (s := s) (fuel := n + 1) allocates
    rw [evaluated] at keep
    obtain ⟨_, final, wrote, hs, _⟩ := total_modifyObj a (Obj.withWrite Obj.freeze) mid midSized
    have kept := modifyObj_keeps a (Obj.withWrite Obj.freeze) keep fresh
    rw [wrote] at kept
    refine ⟨.obj a, final, ?_, hs, kept⟩
    simp only [M.bind_apply, evaluated, objectFreeze, getNonProxyObj, found, ordinary, noProxy, observed, Option.isSome_none, Option.any_none, Bool.false_eq_true, ↓reduceIte, writeObj_of_region nonzero, wrote]
    rfl

/-- The ambient method and its receiver are read at the actual call. The
existing total, allocation-only fragment proves the record argument itself. -/
def check (promises : List HostPromise) (e : Expr) : Option (PLift (AllocatingInitializer promises e)) :=
  match e with
  | .callMethod (.prim (.globalRef global) []) (.str key) [.obj ps] =>
    if h : global = "Object" ∧ key = "freeze" ∧ .intrinsic .objectFreeze ∈ HostPromise.closure promises ∧
        (Expr.obj ps).total = true ∧ (Expr.obj ps).allocOnly = true ∧
        (Expr.obj ps).readsNow.isEmpty && (Expr.obj ps).keyReads.isEmpty then
      some ⟨by
        obtain ⟨rfl, rfl, premise, total, allocs, noReads⟩ := h
        simp only [Bool.and_eq_true, List.isEmpty_iff] at noReads
        exact checked premise total allocs noReads.1 noReads.2⟩
    else none
  | _ => none

end CoreJS.FreezeInitializer
