import EsmSplit.CoreJS.AllocatingInitializer

namespace CoreJS.FreezeInitializer

/-- A successful native freeze returns its argument. The same heap address is
now nonextensible and carries exactly the frozen descriptors, in key order. -/
theorem frozen_object {s t : State w} {a : Addr} {o : Obj} (before : s.objAt a = some o)
    (ran : objectFreeze (.obj a) s = .ok result t) :
    result = .obj a ∧ t.objAt a = some o.freeze := by
  obtain ⟨u, _, wrote, returned⟩ := bind_ok ran
  cases returned
  cases u
  exact ⟨rfl, Obj.withWrite_freeze o ▸ modifyObj_self before (writeObj_ok wrote).2⟩

private def expression (ps : List PropDef) : Expr :=
  .callMethod (.prim (.globalRef "Object") []) (.str "freeze") [.obj ps]

/-- A successful literal returns the address it allocated, regardless of its
property definitions. The allocation was fresh in the initial state. -/
private theorem literal_address {s t : State w} {ps : List PropDef}
    (h : evalExpr n env (.obj ps) s = .ok v t) :
    ∃ a, v = .obj a ∧ a.region = s.region ∧ s.objAt a = none := by
  cases n with
  | zero => cases h
  | succ n =>
    obtain ⟨a, mid, allocated, rest⟩ := bind_ok h
    obtain ⟨_, _, _, returned⟩ := bind_ok rest
    cases returned
    exact ⟨a, rfl, alloc_region allocated, (alloc_ok allocated).1⟩

private theorem eval (env : Env) (ps : List PropDef)
    (stable : StableIntrinsic.objectFreeze.Satisfied w) (n : Nat) :
    evalExpr (W := w) (n + 3) env (expression ps) =
      (evalExpr (n + 1) env (.obj ps) >>= objectFreeze) := by
  change
    (readObservedRef (.binding "Object") >>= fun base =>
      getProp (callFn (n + 2)) base (.str "freeze") >>= fun callee =>
        evalArgs (n + 2) env [.obj ps] >>= fun args => callFn (n + 2) callee base args : M w Val) = _
  have binding : (readObservedRef (.binding "Object") : M w Val) = pure (.host "intrinsic.Object") :=
    stable.1.readObservedRef_eq_pure (by decide)
  rw [binding, M.pure_bind]
  change (hostMember StableIntrinsic.objectFreeze.owner StableIntrinsic.objectFreeze.key >>= fun callee =>
    evalArgs (n + 2) env [.obj ps] >>= fun args => callFn (n + 2) callee (.host "intrinsic.Object") args : M w Val) = _
  have route : StableIntrinsic.objectFreeze.dispatched = true := by
    have prefixNe : "intrinsic.Object".startsWith "window." = false :=
      String.startsWith_string_eq_false_iff.mpr (by decide)
    simp [StableIntrinsic.dispatched, StableIntrinsic.objectFreeze, observedHostProperty, prefixNe]
    decide
  rw [StableIntrinsic.member_ok stable route (by decide), M.pure_bind]
  simp only [evalArgs, Expr.argument, Bool.false_eq_true, ↓reduceIte, M.pure_bind, M.bind_assoc]
  apply M.bind_congr_ok
  intro s v t evaluated
  obtain ⟨a, rfl, _, _⟩ := literal_address evaluated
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
      obtain ⟨a, rfl, owned, _⟩ := literal_address evaluated
      exact (local_writeObj (owned.trans hr) _).bind' fun _ => local_pure _
  · refine ⟨(Expr.obj ps).need + 3, fun w hw fuel env s enough sized => ?_⟩
    obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 3 := ⟨fuel - 3, by omega⟩
    rw [eval env ps (HostPromise.closure_worlds hw _ promised)]
    obtain ⟨_, mid, evaluated, midSized⟩ := (total_completes (n + 1)).1 env _ s total allocates (by omega)
      sized (by simp [Initialized, reads]) (by simp [Keyed, keys])
    obtain ⟨a, rfl, region, fresh⟩ := literal_address evaluated
    have nonzero : a.region ≠ 0 := region ▸ sized.2.2
    have keep := allocOnly_extends (W := w) (env := env) (s := s) (fuel := n + 1) allocates
    rw [evaluated] at keep
    obtain ⟨_, final, wrote, hs, _⟩ := total_modifyObj a (Obj.withWrite Obj.freeze) mid midSized
    have kept := modifyObj_keeps a (Obj.withWrite Obj.freeze) keep fresh
    rw [wrote] at kept
    refine ⟨.obj a, final, ?_, hs, kept⟩
    simp only [M.bind_apply, evaluated, objectFreeze, writeObj_of_region nonzero, wrote]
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
