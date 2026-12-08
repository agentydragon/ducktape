import EsmSplit.CoreJS.ClassOrigin
import EsmSplit.CoreJS.LiteralValue

/-! # Own data descriptors established by a fresh record literal

Keys are literal strings and distinct. Values may allocate or read bindings. -/

namespace CoreJS

namespace RecordOrigin

def property (kv : String × Expr) : PropDef :=
  .init (.str kv.1) kv.2

private def dataProps (xs : List (String × Val)) : List (PropertyKey × Property) :=
  xs.map fun (k, v) => (k, .data v true true true)

private theorem fresh_key {xs : List (String × Val)} (h : k ∉ xs.map Prod.fst) :
    (dataProps xs).lookup (PropertyKey.str k) = none ∧ (dataProps xs).any (·.1 == k) = false := by
  induction xs with
  | nil => exact ⟨rfl, rfl⟩
  | cons a rest ih =>
    rcases a with ⟨key, value⟩
    simp only [List.map_cons, List.mem_cons, not_or] at h
    obtain ⟨hl, ha⟩ := ih h.2
    change
      (((PropertyKey.str key, Property.data value true true true) :: dataProps rest).lookup
            (PropertyKey.str k) =
          none) ∧
        ((PropertyKey.str key == .str k) || (dataProps rest).any (·.1 == k)) = false
    have hne : key ≠ k := Ne.symm h.1
    simp [List.lookup_cons, beq_eq_false_iff_ne.mpr h.1, hne, hl, ha]

private def record (xs : List (String × Val)) : Obj :=
  { proto := some objectProto, props := dataProps xs }

def KeepsOtherObjects (a : Addr) (s t : State W) : Prop :=
  ∀ b o, b ≠ a → s.objAt b = some o → t.objAt b = some o

/-- An initializer ran while the parent existed. Its result and all objects it
left other than the parent are available at the end of the literal. -/
def FieldEvaluation (env : Env) (e : Expr) (a : Addr) (t : State W) (v : Val) : Prop :=
  ∃ n s mid parent, s.objAt a = some parent ∧ evalExpr (n + 1) env e s = .ok v mid ∧
    KeepsOtherObjects a mid t

theorem FieldEvaluation.literal {t : State W} (field : FieldEvaluation env e a t v)
    (lit : e.literalValue? = some x) : v = x := by
  obtain ⟨n, s, mid, _, _, run, _⟩ := field
  rw [evalExpr_literalValue lit] at run
  change Res.ok x s = .ok v mid at run
  cases run
  rfl

private theorem add_fresh {s t : State W} (ho : s.objAt a = some (record xs))
    (fresh : k ∉ xs.map Prod.fst) (h : createData a k v s = .ok () t) :
    t.objAt a = some (record (xs ++ [(k, v)])) ∧ KeepsOtherObjects a s t := by
  obtain ⟨hl, ha⟩ := fresh_key fresh
  have hg : getObj a s = .ok (record xs) s := by simp [getObj, ho]
  unfold createData defineOwn at h
  rw [bind_of_ok hg] at h
  simp [record, hl, ownIndexWrite, defineOwnProps, applyDesc] at h
  change
    writeObj a (fun o => { o with props := setOwn o.props k (.data v true true true) }) s =
      .ok () t at h
  have modify := (writeObj_ok h).2
  constructor
  · have hm := modifyObj_self ho modify
    simp only [record, Obj.withWrite, setOwn, ha, Bool.false_eq_true, ite_false] at hm
    simpa [record, dataProps] using hm
  · cases modify
    intro b o different atObj
    rw [objAt_modify s a _ b different]
    exact atObj

private theorem fields_origin (fuel : Nat) (env : Env) (fs : List (String × Expr))
    (xs : List (String × Val)) {s t : State W} (ho : s.objAt a = some (record xs))
    (fresh : (fs.map Prod.fst).Nodup) (sep : ∀ f ∈ fs, f.1 ∉ xs.map Prod.fst)
    (localValues : ∀ f ∈ fs, f.2.allocOnly = true)
    (run : evalProps fuel env a (fs.map property) s = .ok () t) :
    ∃ ys, ys.map Prod.fst = fs.map Prod.fst ∧ t.objAt a = some (record (xs ++ ys)) ∧
      KeepsOtherObjects a s t ∧
      ∀ k e, (k, e) ∈ fs → ∃ v, (k, v) ∈ ys ∧ FieldEvaluation env e a t v := by
  induction fuel generalizing fs xs s t with
  | zero => cases run
  | succ n ih =>
    cases fs with
    | nil =>
      cases run; exact ⟨[], rfl, by simpa using ho, fun _ _ _ h => h, by simp⟩
    | cons f rest =>
      rcases f with ⟨k, e⟩
      simp only [List.map_cons, List.nodup_cons] at fresh
      simp only [List.map_cons, property, evalProps] at run
      cases n with
      | zero => cases run
      | succ m =>
        simp only [evalExpr, pure_bind] at run
        obtain ⟨_, _, hkey, run⟩ := bind_ok run
        cases hkey
        obtain ⟨v, s1, he, run⟩ := bind_ok run
        obtain ⟨_, _, hdata, hrest⟩ := bind_ok run
        have keep :=
          allocOnly_extends (W := W) (fuel := m + 1) (env := env) (s := s)
            (localValues _ List.mem_cons_self)
        change evalExpr (m + 1) env e s = .ok v s1 at he
        change (evalExpr (m + 1) env e s).Keeps s at keep
        rw [he] at keep
        obtain ⟨hoo, retained⟩ := add_fresh (keep.objs _ _ ho) (sep _ List.mem_cons_self) hdata
        obtain ⟨ys, hkeys, hobj, restKeeps, restFields⟩ :=
          ih rest (xs ++ [(k, v)]) hoo fresh.2
            (by
              intro g hg
              simp only [List.map_append, List.map_cons, List.map_nil, List.mem_append,
                List.mem_singleton, not_or]
              exact
                ⟨sep _ (List.mem_cons_of_mem _ hg), fun h => fresh.1 (List.mem_map.mpr ⟨g, hg, h⟩)⟩)
            (fun g hg => localValues _ (List.mem_cons_of_mem _ hg)) hrest
        have afterValue : KeepsOtherObjects a s1 t := fun b o different atObj =>
          restKeeps b o different (retained b o different atObj)
        refine ⟨(k, v) :: ys, by simp [hkeys], by simpa [List.append_assoc] using hobj,
          fun b o different atObj => afterValue b o different (keep.objs b o atObj), ?_⟩
        intro key e' mem
        rcases List.mem_cons.mp mem with head | tail
        · cases head
          exact ⟨v, List.mem_cons_self, m, s, s1, record xs, ho, he, afterValue⟩
        · obtain ⟨value, member, evaluated⟩ := restFields key e' tail
          exact ⟨value, List.mem_cons_of_mem _ member, evaluated⟩

private theorem lookup_record (ys : List (String × Val)) (k : String) (hk : k ∈ ys.map Prod.fst) :
    ∃ v, (record ys).props.lookup (PropertyKey.str k) = some (.data v true true true) := by
  induction ys with
  | nil => cases hk
  | cons f tail ih =>
    rcases f with ⟨key, value⟩
    by_cases heq : k = key
    · subst key; exact ⟨value, by simp [record, dataProps]⟩
    · simp only [List.map_cons, List.mem_cons] at hk
      obtain ⟨v, hv⟩ := ih (hk.resolve_left heq)
      exact
        ⟨v, by
          simpa only [record, dataProps, List.map_cons, List.lookup_cons, PropertyKey.str_beq,
            beq_eq_false_iff_ne.mpr heq] using hv⟩

/-- A successful var declaration establishes a binding to an object in the
declaration's region. Every source key has an own writable, enumerable,
configurable data property, including when its initializer allocated. -/
theorem literalVar_origin {n id : Nat} {env : Env} {x : Name} {fs : List (String × Expr)}
    (fresh : (fs.map Prod.fst).Nodup) (localValues : ∀ f ∈ fs, f.2.allocOnly = true) {s t : State W}
    {flow : Flow} (run : runUnit n env id (.decl .var x (.obj (fs.map property))) s = .ok flow t) :
    ∃ cell a o,
      env.vars.lookup x = some cell ∧
        t.cellAt cell = some ⟨some (.obj a), true⟩ ∧
        a.region = id + 1 ∧
        t.objAt a = some o ∧
        ∀ k ∈ fs.map Prod.fst,
          ∃ v, o.props.lookup (PropertyKey.str k) = some (.data v true true true) := by
  obtain ⟨u, hexec, rfl⟩ := runUnit_ok run
  cases n with
  | zero => cases hexec
  | succ n =>
    unfold execStmt at hexec
    obtain ⟨v, s1, hobj, hw⟩ := bind_ok hexec
    obtain ⟨_, t1, hwrite, hf⟩ := bind_ok hw
    cases hf
    cases n with
    | zero => cases hobj
    | succ n =>
      unfold evalExpr at hobj
      obtain ⟨a, t2, ha, h⟩ := bind_ok hobj
      obtain ⟨_, t3, hp, hv⟩ := bind_ok h
      cases hv
      obtain ⟨ys, hkeys, hob, _, _⟩ :=
        fields_origin n env fs [] (alloc_objAt ha) fresh (by simp) localValues hp
      obtain ⟨cell, hl, hb, hh⟩ := writeVar_origin hwrite
      refine ⟨cell, a, record ys, hl, hb, alloc_region ha, ?_, ?_⟩
      · simpa [State.objAt, hh] using hob
      · intro k hk
        exact lookup_record ys k (hkeys.symm ▸ hk)

private theorem lookup_member {ys : List (String × Val)} (distinct : (ys.map Prod.fst).Nodup)
    (mem : (k, x) ∈ ys) :
    (record ys).props.lookup (PropertyKey.str k) = some (.data x true true true) := by
  induction ys with
  | nil => cases mem
  | cons f tail ih =>
    rcases f with ⟨key, value⟩
    simp only [List.map_cons, List.nodup_cons] at distinct
    rcases List.mem_cons.mp mem with head | later
    · cases head; simp [record, dataProps]
    · have heq : k ≠ key := fun eq =>
        distinct.1 (eq ▸ List.mem_map.mpr ⟨(k, x), later, rfl⟩)
      simpa only [record, dataProps, List.map_cons, List.lookup_cons, PropertyKey.str_beq,
        beq_eq_false_iff_ne.mpr heq] using ih distinct.2 later

/-- Successful evaluation of a record literal with distinct static keys and
allocation-only values establishes own data descriptors for the evaluated
fields on the fresh address. -/
theorem literalRecord_origin (fs : List (String × Expr)) (fresh : (fs.map Prod.fst).Nodup)
    (allocs : ∀ f ∈ fs, f.2.allocOnly = true) {s t : State W}
    (run : evalExpr n env (.obj (fs.map property)) s = .ok v t) :
    ∃ a o,
      v = .obj a ∧ a.region = s.region ∧
      s.objAt a = none ∧
      t.objAt a = some o ∧ o.proto = some objectProto ∧ o.integerView = none ∧
      (∀ k, k ∉ fs.map Prod.fst → o.props.lookup (.str k) = none) ∧
        ∀ k e, (k, e) ∈ fs → ∃ value,
          o.props.lookup (.str k) = some (.data value true true true) ∧ FieldEvaluation env e a t value := by
  cases n with
  | zero => cases run
  | succ n =>
    unfold evalExpr at run
    obtain ⟨a, s1, allocates, run⟩ := bind_ok run
    obtain ⟨_, s2, fields, result⟩ := bind_ok run
    cases result
    obtain ⟨ys, keys, complete, _, evaluated⟩ :=
      fields_origin n env fs [] (alloc_objAt allocates) fresh (by simp) allocs fields
    refine ⟨a, record ys, rfl, alloc_region allocates, (alloc_ok allocates).1, by simpa using complete, rfl, rfl, ?_, ?_⟩
    · intro k missing
      exact (fresh_key (keys.symm ▸ missing)).1
    intro k e mem
    obtain ⟨value, member, origin⟩ := evaluated k e mem
    exact ⟨value, lookup_member (by rw [keys]; exact fresh) member, origin⟩

end RecordOrigin

end CoreJS
