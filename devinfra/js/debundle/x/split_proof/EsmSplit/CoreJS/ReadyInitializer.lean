import EsmSplit.CoreJS.ClassOrigin
import EsmSplit.CoreJS.Frame

/-! An initializer built from primitives, binding reads, arrays and object
literals with string keys does not throw once every binding it reads is
initialized. A moved declaration of this shape therefore cannot throw ahead of
the units it crosses. Classes are excluded: defining a static `prototype`
throws in the model. -/

namespace CoreJS

variable {W : World}

/-- Every outcome except a JavaScript exception. -/
def Res.NoThrow {α : Type} : Res W α → Prop
  | .throw _ _ => False
  | _ => True

theorem noThrow_bind {α β : Type} {m : M W α} {f : α → M W β} {s : State W}
    (hm : (m s).NoThrow) (hf : ∀ a s', m s = .ok a s' → (f a s').NoThrow) :
    ((m >>= f) s).NoThrow := by
  rw [M.bind_apply]
  cases h : m s with
  | ok a s' => exact hf a s' h
  | throw v s' => rw [h] at hm; exact hm.elim
  | unknown why s' => trivial
  | fuel => trivial

theorem noThrow_pure {α : Type} (a : α) (s : State W) : ((pure a : M W α) s).NoThrow :=
  trivial

/-- A value operation that can only give up, never raise a language error. -/
theorem noThrow_lift {α : Type} {x : Except Abort α} (hx : ∀ k msg, x ≠ .error (.error k msg))
    (s : State W) : ((lift x : M W α) s).NoThrow := by
  rcases x with (⟨k, msg⟩ | why) | a
  · exact (hx k msg rfl).elim
  · trivial
  · trivial

theorem lift_ok_state {α : Type} {x : Except Abort α} {s s' : State W} {a : α}
    (h : (lift x : M W α) s = .ok a s') : s' = s := by
  rcases x with (_ | _) | _ <;> simp [lift, throwErr, throwVal, unknown, pure] at h
  exact h.2.symm

theorem noThrow_alloc (o : Obj) (s : State W) : ((alloc o : M W Addr) s).NoThrow := by
  unfold alloc
  split <;> trivial

mutual
/-- The initializer fragment: primitives, binding reads, arrays and string-keyed object literals. -/
def Expr.ready : Expr → Bool
  | .undef | .null | .bool _ | .num _ | .str _ | .var _ => true
  | .arr elems => readyAll elems
  | .obj props => readyProps props
  | _ => false
def readyAll : List Expr → Bool
  | [] => true
  | e :: es => e.ready && readyAll es
def readyProps : List PropDef → Bool
  | [] => true
  | .init (.str _) v :: ps => v.ready && readyProps ps
  | _ :: _ => false
end

/-- Each name resolves to a binding outside its TDZ. -/
def Initialized (s : State W) (env : Env) (names : List Name) : Prop :=
  ∀ x ∈ names, ∃ c b v, env.vars.lookup x = some c ∧ s.cellAt c = some b ∧ b.value = some v

theorem Initialized.of_cells {s s' : State W} {env names} (h : Initialized s env names)
    (cells : ∀ c b, s.cellAt c = some b → s'.cellAt c = some b) : Initialized s' env names :=
  fun x hx =>
    let ⟨c, b, v, hl, hc, hv⟩ := h x hx
    ⟨c, b, v, hl, cells c b hc, hv⟩

theorem Initialized.sub {s : State W} {env names names'} (h : Initialized s env names)
    (sub : ∀ x ∈ names', x ∈ names) : Initialized s env names' :=
  fun x hx => h x (sub x hx)

theorem readVar_noThrow {env : Env} {x : Name} {s : State W} (h : Initialized s env [x]) :
    (readVar env x s).NoThrow := by
  obtain ⟨c, ⟨value, mutable⟩, v, hl, hc, hv⟩ := h x (by simp)
  simp only at hv
  subst hv
  unfold readVar
  simp only [hl, M.bind_apply, getState, hc]
  trivial

private theorem strictEq_noError (a b : Val) (k : ErrorKind) (msg : String) :
    strictEq a b ≠ .error (.error k msg) := by
  unfold strictEq
  split <;> simp [inspectsHost, pure, Except.pure]

private theorem sameValue_noError (a b : Val) (k : ErrorKind) (msg : String) :
    sameValue a b ≠ .error (.error k msg) := by
  unfold sameValue
  split
  · simp [pure, Except.pure]
  · exact strictEq_noError _ _ _ _

/-- The descriptor `CreateDataProperty` passes. -/
abbrev dataDesc (v : Val) : Desc :=
  { value := some v, writable := some true, enumerable := some true, configurable := some true }

/-- Redefining a configurable property as configurable data succeeds or gives up. -/
private theorem applyDesc_data {cur : Option Property}
    (hc : ∀ p, cur = some p → p.configurable = true) (v : Val) :
    (∃ p, applyDesc cur (dataDesc v) = .ok (some p) ∧ p.configurable = true) ∨
      ∃ why, applyDesc cur (dataDesc v) = .error (.unknown why) := by
  cases cur with
  | none =>
    exact Or.inl ⟨_, rfl, rfl⟩
  | some cur =>
    have conf := hc cur rfl
    cases cur with
    | data v' w e c =>
      simp only [Property.configurable] at conf
      subst conf
      cases h : sameValue v v' with
      | error abort =>
        cases abort with
        | error k msg => exact (sameValue_noError v v' k msg h).elim
        | unknown why =>
          refine Or.inr ⟨why, ?_⟩
          simp [applyDesc, h, Functor.map, Except.map, bind, Except.bind, Property.configurable]
      | ok b =>
        refine Or.inl ⟨.data v true true true, ?_, rfl⟩
        simp [applyDesc, h, Functor.map, Except.map, bind, Except.bind, pure, Except.pure,
          Property.configurable, Property.enumerable]
    | accessor g st e c =>
      simp only [Property.configurable] at conf
      subst conf
      refine Or.inl ⟨.data v true true true, ?_, rfl⟩
      simp [applyDesc, pure, Except.pure, Property.configurable, Property.enumerable]

/-- An ordinary extensible object whose properties are all configurable. -/
def Open (s : State W) (a : Addr) : Prop :=
  ∃ o, s.objAt a = some o ∧ o.frozen = false ∧ o.array = false ∧
    ∀ q ∈ o.props, q.2.configurable = true

private theorem props_lookup_mem {props : List (PropertyKey × Property)} {k : PropertyKey}
    {p : Property} (h : props.lookup k = some p) : (k, p) ∈ props := by
  induction props with
  | nil => simp at h
  | cons q qs ih =>
    obtain ⟨k', p'⟩ := q
    by_cases hk : k = k'
    · subst hk
      simp only [List.lookup_cons_self, Option.some.injEq] at h
      subst h
      exact List.mem_cons_self
    · have hne : (k == k') = false := by simpa using hk
      simp only [List.lookup, hne] at h
      exact List.mem_cons_of_mem _ (ih h)

private theorem mem_setOwn {props : List (PropertyKey × Property)} {k : PropertyKey}
    {p : Property} {q : PropertyKey × Property} (h : q ∈ setOwn props k p) :
    q ∈ props ∨ q.2 = p := by
  unfold setOwn at h
  split at h
  · obtain ⟨⟨k', p'⟩, hm, rfl⟩ := List.mem_map.mp h
    by_cases hk : (k' == k) = true
    · simp [hk]
    · simp [hk, hm]
  · rcases List.mem_append.mp h with h | h
    · exact Or.inl h
    · simp at h; exact Or.inr (by rw [h])

/-- Defining a data property on an open object does not throw, keeps it open
and changes no binding. -/
theorem createData_open {a : Addr} {k : PropertyKey} {v : Val} {s : State W} (h : Open s a) :
    (createData a k v s).NoThrow ∧
      ∀ s', createData a k v s = .ok () s' → Open s' a ∧ s'.cells = s.cells := by
  obtain ⟨o, ho, frozen, array, conf⟩ := h
  have index : ownIndexWrite o k = some none := by simp [ownIndexWrite, array]
  have current : ∀ p, o.props.lookup k = some p → p.configurable = true :=
    fun p hp => conf (k, p) (props_lookup_mem hp)
  have getObj_eq : (getObj a : M W Obj) s = .ok o s := by simp [getObj, ho]
  unfold createData defineOwn
  rcases applyDesc_data current v with ⟨p, hp, pconf⟩ | ⟨why, hp⟩
  · have run :
        (defineOwn a k (dataDesc v) : M W Unit) s =
          modifyObj a (fun o' => { o' with props := defineOwnProps none o' k p }) s := by
      simp [defineOwn, M.bind_apply, getObj_eq, frozen, index, hp, lift, pure]
      rfl
    unfold defineOwn at run
    rw [run]
    refine ⟨trivial, fun s' hs' => ⟨?_, ?_⟩⟩
    · refine ⟨_, modifyObj_self ho hs', frozen, array, fun q hq => ?_⟩
      rcases mem_setOwn (by simpa [defineOwnProps] using hq) with hq | hq
      · exact conf q hq
      · rw [hq]; exact pconf
    · cases hs'; rfl
  · have run : (defineOwn a k (dataDesc v) : M W Unit) s = .unknown why s := by
      simp [defineOwn, M.bind_apply, getObj_eq, frozen, index, hp, lift, unknown]
    unfold defineOwn at run
    rw [run]
    exact ⟨trivial, fun s' hs' => by cases hs'⟩

theorem evalExpr_str_ok {n : Nat} {env : Env} {str : JSString} {s s' : State W} {v : Val}
    (h : evalExpr n env (.str str) s = .ok v s') : v = .str str ∧ s' = s := by
  cases n with
  | zero => simp [evalExpr, outOfFuel] at h
  | succ n =>
    simp only [evalExpr] at h
    cases h
    exact ⟨rfl, rfl⟩

theorem toKey_str_noThrow (str : JSString) (s : State W) : (toKey (.str str) s).NoThrow := by
  unfold toKey
  apply noThrow_lift
  intro k msg
  simp only [toStr, bind, Except.bind, pure, Except.pure]
  split <;> simp

/-- The fragment does not throw from a state where its reads are initialized. -/
theorem ready_noThrow (n : Nat) :
    (∀ env e (s : State W),
        e.ready = true → e.allocOnly = true → Initialized s env e.readsNow →
          (evalExpr n env e s).NoThrow) ∧
      (∀ env es (s : State W),
        readyAll es = true → allocOnlyAll es = true → Initialized s env (readsNowAll es) →
          (evalArgs n env es s).NoThrow) ∧
      (∀ env a ps (s : State W),
        readyProps ps = true → allocOnlyProps ps = true →
          Initialized s env (readsNowProps ps) → Open s a →
          (evalProps n env a ps s).NoThrow) := by
  induction n with
  | zero =>
    refine ⟨fun _ _ _ _ _ _ => ?_, fun _ _ _ _ _ _ => ?_, fun _ _ _ _ _ _ _ _ => ?_⟩
    all_goals first | unfold evalExpr | unfold evalArgs | unfold evalProps
    all_goals trivial
  | succ n ih =>
    obtain ⟨ihE, ihA, ihP⟩ := ih
    refine ⟨fun env e s hr he hi => ?_, fun env es s hr he hi => ?_,
      fun env a ps s hr he hi ho => ?_⟩
    · cases e <;> simp only [Expr.ready, Bool.false_eq_true] at hr
      all_goals unfold evalExpr
      case undef | null | bool | num | str => trivial
      case var x => exact readVar_noThrow (hi.sub fun _ h => by simpa [Expr.readsNow] using h)
      case arr elems =>
        refine noThrow_bind (ihA env elems s hr he (by simpa [Expr.readsNow] using hi))
          fun vs s1 _ => ?_
        exact noThrow_bind (noThrow_alloc _ s1) fun _ _ _ => noThrow_pure _ _
      case obj props =>
        refine noThrow_bind (noThrow_alloc _ s) fun a s1 h1 => ?_
        have opened : Open s1 a := ⟨_, alloc_objAt h1, rfl, rfl, by simp⟩
        refine
          noThrow_bind
            (ihP env a props s1 hr he
              ((by simpa [Expr.readsNow] using hi : Initialized s env _).of_cells
                (alloc_ok h1).2.cells)
              opened)
            fun _ _ _ => noThrow_pure _ _
    · cases es with
      | nil => unfold evalArgs; trivial
      | cons e es =>
        simp only [readyAll, allocOnlyAll, Bool.and_eq_true] at hr he
        simp only [evalArgs, Expr.argument_of_allocOnly he.1, Bool.false_eq_true, ↓reduceIte]
        refine
          noThrow_bind (ihE env e s hr.1 he.1 (hi.sub fun z hz => by simp [readsNowAll, hz]))
            fun v s1 h1 => ?_
        have keep : Extends s s1 := by
          have k := (allocOnly_keeps n).1 env e s s he.1 (Extends.refl s)
          rw [h1] at k
          exact k
        refine noThrow_bind (noThrow_pure _ s1) fun _ s2 h2 => ?_
        cases h2
        refine
          noThrow_bind
            (ihA env es s1 hr.2 he.2
              ((hi.sub fun z hz => by simp [readsNowAll, hz]).of_cells keep.cells))
            fun _ _ _ => noThrow_pure _ _
    · cases ps with
      | nil => unfold evalProps; trivial
      | cons p ps =>
        cases p with
        | init k v =>
          cases k <;> simp only [readyProps, Bool.and_eq_true, Bool.false_eq_true] at hr
          rename_i key
          simp only [allocOnlyProps, Bool.and_eq_true] at he
          unfold evalProps
          refine noThrow_bind (ihE env (.str key) s rfl rfl (by simp [Expr.readsNow, Initialized]))
            fun kv s1 h1 => ?_
          obtain ⟨rfl, rfl⟩ := evalExpr_str_ok h1
          refine noThrow_bind (toKey_str_noThrow key s1) fun name s2 h2 => ?_
          have s2eq : s2 = s1 := by
            unfold toKey at h2
            exact lift_ok_state h2
          subst s2eq
          have hiv : Initialized s2 env v.readsNow :=
            hi.sub fun z hz => by simp [readsNowProps, hz]
          have hips : Initialized s2 env (readsNowProps ps) :=
            hi.sub fun z hz => by simp [readsNowProps, hz]
          refine noThrow_bind (ihE env v s2 hr.1 he.1 hiv) fun vv s3 h3 => ?_
          have keep : Extends s2 s3 := by
            have k := (allocOnly_keeps n).1 env v s2 s2 he.1 (Extends.refl s2)
            rw [h3] at k
            exact k
          obtain ⟨o, hobj, frozen, array, conf⟩ := ho
          have opened : Open s3 a := ⟨o, keep.objs a o hobj, frozen, array, conf⟩
          obtain ⟨safe, after⟩ := createData_open (k := name) (v := vv) opened
          refine noThrow_bind safe fun _ s4 h4 => ?_
          obtain ⟨opened4, cells4⟩ := after s4 h4
          exact
            ihP env a ps s4 hr.2 he.2
              ((hips.of_cells keep.cells).of_cells
                fun c b hc => by rw [State.cellAt, cells4]; exact hc)
              opened4
        | method _ _ => simp [readyProps] at hr
        | getter _ _ => simp [readyProps] at hr
        | setter _ _ => simp [readyProps] at hr
        | proto _ => simp [readyProps] at hr
        | spread _ => simp [readyProps] at hr

/-- A lexical declaration of a ready initializer does not throw once its reads are initialized. -/
theorem decl_noThrow {kind : DeclKind} {x : Name} {e : Expr} (hk : kind ≠ .var)
    (hr : e.ready = true) (ha : e.allocOnly = true) (n : Nat) (env : Env) (s : State W)
    (hi : Initialized s env e.readsNow) : (execStmt n env (.decl kind x e) s).NoThrow := by
  cases n with
  | zero => unfold execStmt; trivial
  | succ n =>
    cases kind
    case var => exact (hk rfl).elim
    all_goals
      unfold execStmt
      refine noThrow_bind ((ready_noThrow n).1 env e s hr ha hi) fun v s1 _ => ?_
      refine noThrow_bind ?_ fun _ _ _ => noThrow_pure _ _
      unfold initVar
      cases List.lookup x env.vars <;> trivial

theorem runUnit_noThrow {n id : Nat} {env : Env} {st : Stmt} {s : State W}
    (h : (execStmt n env st { s with region := id + 1 } : Res W Flow).NoThrow) :
    (runUnit n env id st s).NoThrow := by
  simp only [runUnit, inRegion_result]
  cases hm : (execStmt n env st { s with region := id + 1 } : Res W Flow) <;>
    simp only [hm, Res.NoThrow] at h ⊢

theorem setCell_self {s t : State W} {c : Addr} {b : Binding} {v : Val}
    (hc : s.cellAt c = some b) (h : setCell c v s = .ok () t) :
    t.cellAt c = some { b with value := some v } := by
  cases h
  unfold State.cellAt at hc ⊢
  simp only [Array.getElem?_modify, ↓reduceIte]
  cases hh : s.cells[c.region]? with
  | none => simp [hh] at hc
  | some bs =>
    have hi : bs[c.index]? = some b := by simpa [hh] using hc
    simp [Array.getElem?_modify, hi]

/-- A completed lexical declaration with an allocation-only initializer leaves
its existing binding initialized. -/
theorem decl_initializes {kind : DeclKind} {x : Name} {e : Expr} {c : Addr} {b : Binding}
    (hk : kind ≠ .var) (ha : e.allocOnly = true) {n : Nat} {env : Env} {s t : State W}
    {f : Flow} (hl : env.vars.lookup x = some c) (hc : s.cellAt c = some b)
    (run : execStmt n env (.decl kind x e) s = .ok f t) :
    ∃ b' v, t.cellAt c = some b' ∧ b'.value = some v := by
  cases n with
  | zero => simp [execStmt, outOfFuel] at run
  | succ n =>
    cases kind
    case var => exact (hk rfl).elim
    all_goals
      unfold execStmt at run
      obtain ⟨v, s1, h1, rest⟩ := bind_ok run
      have keep : Extends s s1 := by
        have k := (allocOnly_keeps n).1 env e s s ha (Extends.refl s)
        rw [h1] at k
        exact k
      obtain ⟨_, s2, h2, rest⟩ := bind_ok rest
      cases rest
      unfold initVar at h2
      rw [hl] at h2
      exact ⟨_, v, setCell_self (keep.cells c b hc) h2, rfl⟩

end CoreJS
