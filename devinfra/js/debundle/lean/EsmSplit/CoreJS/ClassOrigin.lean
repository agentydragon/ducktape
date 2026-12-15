module

public import EsmSplit.CoreJS.Reachability

@[expose] public section

/-! # Heritage established by a class declaration

A class with literal methods, accessors, and deferred instance fields gives
its binding a constructor with an own data property `prototype`. Installing
members preserves that descriptor when static methods and accessors use other keys.
-/

namespace CoreJS

variable {W : World}

/-- Fixed keys, with the constructor's own prototype reserved. -/
def heritageMembers : List ClassMember → Bool
  | [] => true
  | .method static (.str key) _ :: rest | .getter static (.str key) _ :: rest |
    .setter static (.str key) _ :: rest =>
    (!static || key.toString? != some "prototype") && heritageMembers rest
  | .field false (.str _) _ :: rest => heritageMembers rest
  | _ :: _ => false

private theorem heritageMembers_noStaticInitializers {ms : List ClassMember}
    (h : heritageMembers ms = true) (keys : List (Bool × PropertyKey)) :
    staticInitializers ms keys = [] := by
  induction ms generalizing keys with
  | nil => rfl
  | cons m ms ih =>
    cases m with
    | field static key init =>
      cases static <;> cases key <;> simp only [heritageMembers, Bool.false_eq_true] at h
      cases keys <;> simp [staticInitializers, ih h]
    | staticBlock _ => simp [heritageMembers] at h
    | method static key f | getter static key f | setter static key f =>
      cases key <;> simp only [heritageMembers, Bool.false_eq_true, Bool.and_eq_true] at h
      exact ih h.2 keys

/-- The parts of a constructor used by the heritage lookup. -/
def OwnClassPrototype (s : State W) (a p : Addr) (code : Code) : Prop :=
  ∃ o, s.objAt a = some o ∧ o.proxy = none ∧ o.code = some code ∧
    o.props.lookup (.str "prototype") = some (.data (.obj p) false false false)

theorem OwnClassPrototype.extend {s t : State W} {a p code}
    (h : OwnClassPrototype s a p code) (ext : Extends s t) : OwnClassPrototype t a p code :=
  let ⟨o, obj, ordinary, hc, hp⟩ := h
  ⟨o, ext.objs a o obj, ordinary, hc, hp⟩

theorem alloc_objAt {s t : State W} {o : Obj} {a : Addr} (h : alloc o s = .ok a t) :
    t.objAt a = some o := by
  unfold alloc at h
  split at h
  · rename_i objs hobjs
    cases h
    rw [objAt_push hobjs] <;> simp
  · cases h

theorem modifyObj_self {s t : State W} {f : Obj → Obj} {a : Addr} {o : Obj}
    (ho : s.objAt a = some o) (h : modifyObj a f s = .ok () t) : t.objAt a = some (f o) := by
  cases h
  unfold State.objAt at ho ⊢
  simp only [Array.getElem?_modify, ↓reduceIte]
  cases hh : s.heap[a.region]? with
  | none => simp [hh] at ho
  | some objs =>
    have hi : objs[a.index]? = some o := by simpa [hh] using ho
    simp [Array.getElem?_modify, hi]

private theorem defineOwn_result {s t : State W} {a : Addr} {key : PropertyKey}
    {desc : Desc} (h : defineOwn a key desc s = .ok () t) :
    ∃ growth value, modifyObj a (Obj.withWrite fun o => { o with props := defineOwnProps growth o key value }) s = .ok () t := by
  unfold defineOwn defineOwnWith at h
  obtain ⟨o, s1, ho, hrest⟩ := bind_ok h
  have hs1 := (inert_getNonProxyObj a).ok ho
  subst s1
  split at hrest
  · cases hrest
  split at hrest
  · cases hrest
  split at hrest
  · cases hrest
  · obtain ⟨p, s2, hp, hdefine⟩ := bind_ok hrest
    have hs2 := (inert_lift _).ok hp
    subst s2
    cases p with
    | none => cases hdefine
    | some prop => exact ⟨_, prop, (writeObj_ok hdefine).2⟩

private theorem lookup_map_replace {k k' : PropertyKey} {p : Property} (h : k' ≠ k) :
    ∀ props : List (PropertyKey × Property),
      (props.map fun (q : PropertyKey × Property) =>
          if q.1 == k then (q.1, p) else (q.1, q.2)).lookup k' = props.lookup k'
  | [] => rfl
  | (k0, p0) :: qs => by
    have rest := lookup_map_replace (p := p) h qs
    by_cases h0 : k0 = k
    · subst h0
      have hk' : (k' == k0) = false := by simpa using h
      simp only [List.map_cons, beq_self_eq_true, ↓reduceIte, List.lookup, hk']
      exact rest
    · have hb : (k0 == k) = false := by simpa using h0
      simp only [List.map_cons, hb, Bool.false_eq_true, ↓reduceIte, List.lookup]
      split
      · rfl
      · exact rest

private theorem lookup_append_ne {k k' : PropertyKey} {p : Property} (h : k' ≠ k) :
    ∀ props : List (PropertyKey × Property), (props ++ [(k, p)]).lookup k' = props.lookup k'
  | [] => by simp [List.lookup, show (k' == k) = false by simpa using h]
  | (k0, p0) :: qs => by
    simp only [List.cons_append, List.lookup]
    split
    · rfl
    · exact lookup_append_ne (p := p) h qs

theorem lookup_setOwn_ne {props : List (PropertyKey × Property)} {k k' : PropertyKey}
    {p : Property} (h : k' ≠ k) : (setOwn props k p).lookup k' = props.lookup k' := by
  unfold setOwn
  split
  · exact lookup_map_replace h props
  · exact lookup_append_ne h props

theorem toKey_str_cases (k : JSString) (s : State W) :
    (∃ why, toKey (.str k) s = .unknown why s) ∨
      ∃ name, k.toString? = some name ∧ toKey (.str k) s = .ok (.str name) s := by
  unfold toKey
  simp only [toStr, bind, Except.bind, pure, Except.pure]
  cases h : k.toString? with
  | none => exact Or.inl ⟨_, rfl⟩
  | some name => exact Or.inr ⟨name, rfl, rfl⟩

private theorem OwnClassPrototype.defineAway {s t : State W} {a target p code desc key}
    (h : OwnClassPrototype s a p code) (apart : a ≠ target ∨ key ≠ .str "prototype")
    (run : defineOwn target key desc s = .ok () t) : OwnClassPrototype t a p code := by
  obtain ⟨growth, value, writes⟩ := defineOwn_result run
  obtain ⟨o, obj, ordinary, hc, hp⟩ := h
  by_cases same : a = target
  · subst target
    have ne : PropertyKey.str "prototype" ≠ key :=
      (apart.resolve_left (fun h => h rfl)).symm
    refine ⟨_, modifyObj_self obj writes, ?_, ?_, ?_⟩
    · unfold Obj.withWrite
      split <;> cases growth <;> exact ordinary
    · unfold Obj.withWrite
      split <;> exact hc
    · cases growth <;> simp [defineOwnProps, lookup_setOwn_ne, ne, hp]
  · cases writes
    exact ⟨o, (objAt_modify _ _ _ _ same).trans obj, ordinary, hc, hp⟩

private theorem evalMembers_preserves_heritage (n : Nat) (env : Env) (proto ctor : Addr)
    (hne : ctor ≠ proto) (ms : List ClassMember) (hm : heritageMembers ms = true)
    {s t : State W} {keys : List (Bool × PropertyKey)} {p code} (ho : OwnClassPrototype s ctor p code)
    (h : evalMembers n env proto ctor ms s = .ok keys t) : OwnClassPrototype t ctor p code := by
  induction n generalizing ms s t keys with
  | zero => cases h
  | succ n ih =>
    cases ms with
    | nil =>
      cases h; exact ho
    | cons m ms =>
      cases m with
      | field static k init =>
        cases static <;> cases k <;> simp only [heritageMembers, Bool.false_eq_true] at hm
        unfold evalMembers at h
        obtain ⟨key, s1, hk, h1⟩ := bind_ok h
        have hs1 := (evalExpr_str_inert n env _).ok hk
        subst s1
        obtain ⟨name, s2, hn, h2⟩ := bind_ok h1
        have hs2 := (inert_lift _).ok hn
        subst s2
        obtain ⟨field, s3, hfield, h3⟩ := bind_ok h2
        cases hfield
        obtain ⟨rest, s4, hrest, hresult⟩ := bind_ok h3
        cases hresult
        exact ih ms hm ho hrest
      | staticBlock _ => simp [heritageMembers] at hm
      | method static k f | getter static k f | setter static k f =>
        cases k <;> simp only [heritageMembers, Bool.false_eq_true, Bool.and_eq_true] at hm
        rename_i text
        unfold evalMembers at h
        obtain ⟨key, s1, hk, h1⟩ := bind_ok h
        have literal : key = .str text ∧ s1 = s := by
          cases n <;> cases hk
          exact ⟨rfl, rfl⟩
        obtain ⟨sameKey, sameState⟩ := literal
        subst key
        subst s1
        obtain ⟨name, s2, hn, h2⟩ := bind_ok h1
        rcases toKey_str_cases text s with ⟨why, stopped⟩ | ⟨spelling, decoded, found⟩
        · rw [stopped] at hn
          cases hn
        rw [found] at hn
        cases hn
        obtain ⟨value, s3, hf, h3⟩ := bind_ok h2
        have hfunc : (Res.ok value s3).Keeps s := by
          rw [← hf]
          exact makeClassMethod_keeps _ _ _ _ _ (Extends.refl s)
        obtain ⟨_, s4, hd, h4⟩ := bind_ok h3
        have away : ctor ≠ (if static then ctor else proto) ∨ PropertyKey.str spelling ≠ .str "prototype" := by
          cases static with
          | false => exact Or.inl hne
          | true =>
            refine Or.inr ?_
            intro eq
            have different : text.toString? ≠ some "prototype" := by simpa using hm.1
            exact different (by simpa only [PropertyKey.str.inj eq] using decoded)
        have hother := (ho.extend hfunc).defineAway away hd
        obtain ⟨field, s5, hnone, h5⟩ := bind_ok h4
        cases hnone
        obtain ⟨rest, s6, hrest, hresult⟩ := bind_ok h5
        cases hresult
        exact ih ms hm.2 hother hrest

private theorem evalExpr_class_origin {n : Nat} {env : Env} {name : DisplayName} {self : Bool} {ctor : Func}
    {ms : List ClassMember} (hm : heritageMembers ms = true) {s t : State W} {v : Val}
    (h : evalExpr n env (.cls name self ctor ms) s = .ok v t) :
    ∃ a p closed fields, v = .obj a ∧ a.region = s.region ∧
      OwnClassPrototype t a p (.closure ctor closed fields) := by
  cases n with
  | zero => cases h
  | succ n =>
    unfold evalExpr at h
    obtain ⟨env', s0, scope, h⟩ := bind_ok h
    have scopeExt := selfScope_keeps env self name.spelling (Extends.refl s)
    rw [scope] at scopeExt
    obtain ⟨proto, s1, hp, h⟩ := bind_ok h
    obtain ⟨c, s2, hc, h⟩ := bind_ok h
    have hcObj := alloc_objAt hc
    have hne : c ≠ proto := by
      intro he
      have hfree := (alloc_ok hc).1
      rw [he, alloc_objAt hp] at hfree
      cases hfree
    obtain ⟨_, s3, hback, hmembers⟩ := bind_ok h
    have current : proto.region = s2.region :=
      (alloc_region hp).trans ((alloc_ok hp).2.region.symm.trans (alloc_ok hc).2.region.symm)
    simp only [initializeObj, current, ↓reduceIte] at hback
    have hsame : s3.objAt c = s2.objAt c := by
      cases hback
      exact objAt_modify _ _ _ _ hne
    obtain ⟨keys, s4, hmRun, hfinish⟩ := bind_ok hmembers
    let closed := { env' with home := some proto }.capture (ctor.free ++ freeMembers ms)
    have currentCtor : OwnClassPrototype s3 c proto (.closure ctor closed []) :=
      ⟨_, hsame.trans hcObj, rfl, rfl, rfl⟩
    obtain ⟨o, ho, ordinary, _, desc⟩ :=
      evalMembers_preserves_heritage n env' proto c hne ms hm currentCtor hmRun
    let fields := (keys.zip (fieldInits ms)).filterMap fun ((static, k), init) =>
      if static then none else some (k, init)
    rw [heritageMembers_noStaticInitializers hm keys] at hfinish
    obtain ⟨_, s5, hu, hinit⟩ := bind_ok hfinish
    have hfound := modifyObj_self ho hu
    obtain ⟨_, s6, hi, hfields⟩ := bind_ok hinit
    have heap : s6.heap = s5.heap := by
      cases self
      · cases hi; rfl
      · change initVar env' name.spelling (.obj c) s5 = .ok () s6 at hi
        cases found : env'.vars.lookup name.spelling <;> simp only [initVar, found] at hi <;> cases hi
        rfl
    obtain ⟨_, s7, he, hresult⟩ := bind_ok hfields
    cases he
    cases hresult
    have region := (alloc_region hc).trans ((alloc_ok hp).2.region.trans scopeExt.region)
    refine ⟨c, proto, closed, fields, rfl, region, { o with code := some (.closure ctor closed fields) }, ?_, ordinary, rfl, desc⟩
    simpa only [State.objAt, heap] using hfound

theorem writeVar_origin {env : Env} {x : Name} {v : Val} {s t : State W}
    (h : writeVar env x v s = .ok () t) :
    ∃ c, env.vars.lookup x = some c ∧ t.cellAt c = some ⟨some v, true⟩ ∧ t.heap = s.heap := by
  unfold writeVar at h
  cases hx : env.vars.lookup x with
  | none =>
    rw [hx] at h; cases h
  | some c =>
    rw [hx] at h
    change
      (match s.cellAt c with
            | some { value := some _, mutable := true } => setCell c v
            | some { value := some _, mutable := false } =>
              throwErr .type "assignment to constant variable"
            | _ => throwErr .reference s!"cannot access '{x}' before initialization" :
            M W Unit)
          s =
        .ok () t at h
    cases hb : s.cellAt c with
    | none =>
      rw [hb] at h; cases h
    | some b =>
      rcases b with ⟨_ | _, _ | _⟩ <;> rw [hb] at h <;> cases h
      refine ⟨c, rfl, ?_, rfl⟩
      change (s.assign c v).cellAt c = _
      simp [State.cellAt_assign_self, hb]

/-- A reached binding denotes a constructor with a known own prototype. -/
def ClassBinding (cell : Addr) (s : State W) : Prop :=
  ∃ a p f closed fields mutable, s.cellAt cell = some ⟨some (.obj a), mutable⟩ ∧
    a.region = cell.region ∧ f.kind = .classCtor ∧ OwnClassPrototype s a p (.closure f closed fields)

theorem ClassBinding.extend {cell : Addr} {s t : State W} (h : ClassBinding cell s)
    (ext : Extends s t) : ClassBinding cell t := by
  obtain ⟨a, p, f, env, fields, m, b, region, kind, ctor⟩ := h
  exact ⟨a, p, f, env, fields, m, ext.cells _ _ b, region, kind, ctor.extend ext⟩

theorem ClassBinding.transfer {cell : Addr} {s t : State W} (h : ClassBinding cell s)
    (heap : t.heap[cell.region]? = s.heap[cell.region]?)
    (cells : t.cells[cell.region]? = s.cells[cell.region]?) : ClassBinding cell t := by
  obtain ⟨a, p, f, env, fields, m, b, region, kind, o, obj, ordinary, code, prototype⟩ := h
  exact ⟨a, p, f, env, fields, m, by simpa only [State.cellAt, cells] using b, region, kind,
    o, by simpa only [State.objAt, region, heap] using obj, ordinary, code, prototype⟩

/-- A successful `var` declaration writes the constructor to an existing mutable binding. -/
theorem classVar_origin {n id : Nat} {env : Env} {x : Name} {name : DisplayName}
    {self : Bool} {ctor : Func} {ms : List ClassMember} (hm : heritageMembers ms = true)
    (kind : ctor.kind = .classCtor) (home : ∀ c, env.vars.lookup x = some c → c.region = id + 1)
    {s t : State W} {flow : Flow}
    (h : runUnit n env id (.decl .var x (.cls name self ctor ms)) s = .ok flow t) :
    ∃ cell, env.vars.lookup x = some cell ∧ cell.region = id + 1 ∧ ClassBinding cell t := by
  obtain ⟨u, hexec, rfl⟩ := runUnit_ok h
  cases n with
  | zero => cases hexec
  | succ n =>
    unfold execStmt at hexec
    obtain ⟨v, mid, hc, hwrite⟩ := bind_ok hexec
    obtain ⟨_, _, hw, hresult⟩ := bind_ok hwrite
    cases hresult
    obtain ⟨a, p, closed, fields, rfl, region, o, atObj, ordinary, code, descriptor⟩ := evalExpr_class_origin hm hc
    obtain ⟨cell, hl, binding, heap⟩ := writeVar_origin hw
    exact ⟨cell, hl, home _ hl, a, p, ctor, closed, fields, true, binding, region.trans (home _ hl).symm,
      kind, o, by simpa only [State.objAt, heap] using atObj, ordinary, code, descriptor⟩

/-- A successful class initializer certifies the descriptor in the reached heap. -/
theorem classBinding_origin {n id : Nat} {env : Env} {x : Name} {name : DisplayName}
    {self : Bool} {ctor : Func} {ms : List ClassMember} {cell : Addr}
    (hm : heritageMembers ms = true) (kind : ctor.kind = .classCtor)
    (dest : env.vars.lookup x = some cell) (home : cell.region = id + 1)
    (allocates : (Expr.cls name self ctor ms).allocOnly = true) {s t : State W} {flow : Flow}
    (present : (s.cellAt cell).isSome) (h : runUnit n env id (.decl .let_ x (.cls name self ctor ms)) s = .ok flow t) :
    ClassBinding cell t := by
  obtain ⟨u, hexec, rfl⟩ := runUnit_ok h
  cases n with
  | zero => cases hexec
  | succ n =>
    unfold execStmt at hexec
    obtain ⟨v, mid, hc, hwrite⟩ := bind_ok hexec
    obtain ⟨_, _, hw, hresult⟩ := bind_ok hwrite
    cases hresult
    obtain ⟨a, p, closed, fields, rfl, region, o, atObj, ordinary, code, descriptor⟩ := evalExpr_class_origin hm hc
    obtain ⟨binding, hb⟩ := Option.isSome_iff_exists.mp present
    have ext := allocOnly_extends allocates n env { s with region := id + 1 }
    rw [hc] at ext
    have midBound := ext.cells cell binding hb
    simp only [initVar, dest] at hw
    cases hw
    refine ⟨a, p, ctor, closed, fields, binding.mutable, ?_, region.trans home.symm, kind, o, atObj, ordinary, code, descriptor⟩
    change (mid.assign cell (.obj a)).cellAt cell = _
    simp [State.cellAt_assign_self, midBound]

end CoreJS

end
