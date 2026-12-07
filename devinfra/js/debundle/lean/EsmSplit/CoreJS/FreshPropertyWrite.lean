import EsmSplit.CoreJS.ReadyCompletion

namespace CoreJS.FreshPropertyWrite

private def emptyObject : Obj := { proto := some objectProto, props := [] }

private def withoutPrototype (o : Obj) : Obj := { o with proto := none }

private def insertField (k : PropertyKey) (v : Val) (o : Obj) : Obj :=
  { o with props := setOwn o.props k (.data v true true true) }

/-- On an extensible ordinary receiver with no prototype and no own key, the
first strict assignment inserts an own data property. Its lookup cannot call
a setter. The ordinary write guard still applies. -/
theorem setFrom_nullProto {w : World} {s : State w} {a : Addr} {o : Obj} (call : Call w)
    (k : PropertyKey) (v : Val) (atReceiver : s.objAt a = some o)
    (proto : o.proto = none) (absent : o.props.lookup k = none)
    (ordinary : o.array = false) (extensible : o.frozen = false) :
    setFrom call a (.obj a) k v s = writeObj a (insertField k v) s := by
  have lookup : lookupProp a k s = .ok none s := by
    change Res.ok (findProp s s.objectCount a k) s = _
    cases s.objectCount with
    | zero => rfl
    | succ n => simp [findProp, atReceiver, absent, proto]
  simp only [setFrom, M.bind_apply, lookup, setOnReceiver, getObj, atReceiver, absent,
    defineOwn, extensible, ordinary, Bool.false_and, Bool.false_eq_true, ↓reduceIte,
    ownIndexWrite, Option.isNone_some, Option.getD_some]
  rfl

private def expression (key value : JSString) : Expr :=
  .assign (.member (.obj [.proto .null]) (.str key)) (.str value)

private def run (k : PropertyKey) (v : Val) : M w Val := do
  let a ← alloc emptyObject
  modifyObj a withoutPrototype
  writeObj a (insertField k v)
  pure v

private theorem eval_write (env : Env) (n : Nat) {text : JSString} {key : String}
    (decodes : text.toString? = some key) (value : JSString) :
    evalExpr (W := w) (n + 5) env (expression text value) = run (.str key) (.str value) := by
  simp only [expression, evalExpr, evalTarget, evalProps, M.pure_bind, M.bind_assoc, run]
  apply M.bind_congr_ok
  intro s a s1 allocates
  simp only [M.bind_apply, modifyObj]
  let s2 : State w := { s1 with heap := s1.heap.modify a.region (·.modify a.index withoutPrototype) }
  have modified : modifyObj a withoutPrototype s1 = .ok () s2 := rfl
  have receiver := modifyObj_self (alloc_objAt allocates) modified
  change (setProp (callFn (n + 4)) (.obj a) (.str text) (.str value) >>= fun _ => pure (Val.str value)) s2 =
    (writeObj a (insertField (.str key) (.str value)) >>= fun _ => pure (Val.str value)) s2
  have step : setProp (callFn (n + 4)) (.obj a) (.str text) (.str value) s2 =
      writeObj a (insertField (.str key) (.str value)) s2 := by
    simp only [setProp, M.bind_apply, toKey_literal decodes]
    exact setFrom_nullProto _ _ _ receiver rfl rfl rfl rfl
  simp only [M.bind_apply, step]

private theorem frames {text : JSString} {key : String} (decodes : text.toString? = some key)
    (value : JSString) (r fuel : Nat) (env : Env) :
    Local r (fun _ => False) (evalExpr (W := w) fuel env (expression text value)) := by
  match fuel with
  | 0 | 1 | 2 => exact local_outOfFuel
  | 3 | 4 =>
    simp only [expression, evalExpr, evalTarget, evalProps, M.pure_bind, M.bind_assoc]
    apply (local_alloc _).bind'
    intro a
    exact local_outOfFuel
  | n + 5 =>
    rw [eval_write env n decodes]
    apply (local_alloc _).bind
    rintro a ⟨s, t, hr, ha⟩
    have own := (alloc_region ha).trans hr
    exact (local_modifyObj own _).seq ((local_writeObj own _).bind' fun _ => local_pure _)

private theorem completes {text : JSString} {key : String} (decodes : text.toString? = some key)
    (value : JSString) (n : Nat) (env : Env) (s : State w) (hs : Sized s) :
    ∃ v t, evalExpr (n + 5) env (expression text value) s = .ok v t ∧ Sized t ∧ Extends s t := by
  rw [eval_write env n decodes]
  obtain ⟨a, t, ha, ht, _⟩ := total_alloc emptyObject s hs
  have fresh := (alloc_ok ha).1
  obtain ⟨u, t', hm, ht', _⟩ := total_modifyObj a withoutPrototype t ht
  have keep := modifyObj_keeps a withoutPrototype (alloc_ok ha).2 fresh
  rw [hm] at keep
  have region : a.region ≠ 0 := alloc_region ha ▸ hs.2.2
  let f := Obj.withWrite (insertField (.str key) (.str value))
  obtain ⟨_, final, hw, hfinal, _⟩ := total_modifyObj a f t' ht'
  have kept := modifyObj_keeps a f keep fresh
  rw [hw] at kept
  refine ⟨.str value, final, ?_, hfinal, kept⟩
  simp only [run, M.bind_apply, ha, hm, writeObj_of_region region, show Obj.withWrite _ = f from rfl, hw]
  rfl

/-- This assignment creates its own receiver. Every linked position evaluates
the prototype initializer before putting the field, with no intervening call. -/
def check (e : Expr) :
    Option (PLift ((∀ w r fuel env, Local r (fun _ => False) (evalExpr (W := w) fuel env e)) ∧
      ∃ bound, ∀ w fuel env (s : State w), bound ≤ fuel → Sized s →
        ∃ v t, evalExpr fuel env e s = .ok v t ∧ Sized t ∧ Extends s t)) :=
  match e with
  | .assign (.member (.obj [.proto .null]) (.str key)) (.str value) =>
    match h : key.toString? with
    | none => none
    | some name =>
      some ⟨fun _ => frames h value, 5, fun _ fuel env s enough hs => by
        obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 5 := ⟨fuel - 5, by omega⟩
        exact completes h value n env s hs⟩
  | _ => none

end CoreJS.FreshPropertyWrite
