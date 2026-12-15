module

public import EsmSplit.CoreJS.Frame
public import EsmSplit.CoreJS.Split
public import EsmSplit.Semantics

@[expose] public section

/-!
# CoreJS: a unit that only allocates sees and changes its own region and nothing else

`Local r R m`: run in region `r`, the computation `m` reads only the objects and bindings of region `r` and the
bindings `R`, and changes only region `r`. Two states that agree on those give it the same value, and it changes both
the same way: it replaces region `r` by the same contents.
-/

namespace CoreJS

variable {W : World}

/-! ## Replacing a region -/

/-- `s` with region `r` replaced: its objects by `H`, its bindings by `C`. Nothing else changes. -/
def State.put (s : State W) (r : Nat) (H : Array Obj) (C : Array Binding) : State W :=
  { s with
    heap := s.heap.set! r H, cells := s.cells.set! r C }

theorem set!_getElem? {α : Type} (xs : Array α) (r : Nat) (d : α) (j : Nat) :
    (xs.set! r d)[j]? = if r = j then (if r < xs.size then some d else none) else xs[j]? := by
  simp [Array.set!, Array.getElem?_setIfInBounds]

theorem set!_same {α : Type} {xs : Array α} {r : Nat} {o : Option α} (h : xs[r]? = o) (d : α) :
    xs.set! r (o.getD d) = xs := by
  refine Array.ext_getElem? fun j => ?_
  rw [set!_getElem?]
  by_cases hj : r = j
  · subst hj
    by_cases hlt : r < xs.size
    · simp only [hlt, ↓reduceIte]; rw [← h, Array.getElem?_eq_getElem hlt]; rfl
    · simp only [hlt, ↓reduceIte]; rw [Array.getElem?_eq_none (Nat.not_lt.1 hlt)]
  · simp [hj]

theorem lt_iff_of_getElem? {α : Type} {xs : Array α} {ys : Array α} {r : Nat}
    (h : xs[r]? = ys[r]?) : r < xs.size ↔ r < ys.size := by
  constructor
  · intro hx
    rcases Nat.lt_or_ge r ys.size with hy | hy
    · exact hy
    · rw [Array.getElem?_eq_getElem hx, Array.getElem?_eq_none hy] at h; cases h
  · intro hy
    rcases Nat.lt_or_ge r xs.size with hx | hx
    · exact hx
    · rw [Array.getElem?_eq_getElem hy, Array.getElem?_eq_none hx] at h; cases h

@[simp]
theorem State.put_region (s : State W) (r : Nat) (H : Array Obj) (C : Array Binding) :
    (s.put r H C).region = r' ↔ s.region = r' :=
  Iff.rfl

theorem State.put_put (s : State W) (r : Nat) (H H' : Array Obj) (C C' : Array Binding) :
    (s.put r H C).put r H' C' = s.put r H' C' := by
  simp [State.put, Array.set!, Array.setIfInBounds_setIfInBounds]

theorem set!_comm {α : Type} (xs : Array α) {r q : Nat} (h : r ≠ q) (a b : α) :
    (xs.set! r a).set! q b = (xs.set! q b).set! r a := by
  refine Array.ext_getElem? fun j => ?_
  simp only [Array.set!, Array.getElem?_setIfInBounds, Array.size_setIfInBounds]
  by_cases hr : r = j <;> by_cases hq : q = j
  · exact absurd (hr.trans hq.symm) h
  all_goals simp [hr, hq]

theorem State.cellAt_put (s : State W) (r : Nat) (H : Array Obj) (C : Array Binding) (c : Addr) :
    (s.put r H C).cellAt c =
      if c.region = r then (if r < s.cells.size then C[c.index]? else none) else s.cellAt c := by
  unfold State.cellAt State.put
  rw [set!_getElem?]
  by_cases hc : c.region = r
  · subst hc; by_cases hlt : c.region < s.cells.size <;> simp [hlt]
  · have : ¬r = c.region := fun h => hc h.symm
    simp [hc, this]

theorem State.objAt_put (s : State W) (r : Nat) (H : Array Obj) (C : Array Binding) (a : Addr) :
    (s.put r H C).objAt a =
      if a.region = r then (if r < s.heap.size then H[a.index]? else none) else s.objAt a := by
  unfold State.objAt State.put
  rw [set!_getElem?]
  by_cases hc : a.region = r
  · subst hc; by_cases hlt : a.region < s.heap.size <;> simp [hlt]
  · have : ¬r = a.region := fun h => hc h.symm
    simp [hc, this]

/-! ## What a computation in region `r` sees -/

/-- `s` and `t` both allocate in region `r`, have the same region `r`, and the same bindings `R`. -/
structure Sees (r : Nat) (R : Addr → Prop) (s t : State W) : Prop where
  region : s.region = r
  region' : t.region = r
  heap : s.heap[r]? = t.heap[r]?
  cells : s.cells[r]? = t.cells[r]?
  reads : ∀ c, R c → s.cellAt c = t.cellAt c

theorem Sees.cellAt {r : Nat} {R : Addr → Prop} {s t : State W} (h : Sees r R s t) {c : Addr}
    (hc : R c ∨ c.region = r) : s.cellAt c = t.cellAt c := by
  rcases hc with hc | hc
  · exact h.reads c hc
  · unfold State.cellAt; rw [hc, h.cells]

theorem Sees.objAt {r : Nat} {R : Addr → Prop} {s t : State W} (h : Sees r R s t) {a : Addr}
    (ha : a.region = r) : s.objAt a = t.objAt a := by
  unfold State.objAt; rw [ha, h.heap]

theorem Sees.put {r : Nat} {R : Addr → Prop} {s t : State W} (h : Sees r R s t) (H : Array Obj)
    (C : Array Binding) : Sees r R (s.put r H C) (t.put r H C) := by
  have hh := lt_iff_of_getElem? h.heap
  have hc := lt_iff_of_getElem? h.cells
  refine ⟨h.region, h.region', ?_, ?_, fun c hR => ?_⟩
  · simp only [State.put, set!_getElem?, ↓reduceIte, hh]
  · simp only [State.put, set!_getElem?, ↓reduceIte, hc]
  · rw [State.cellAt_put, State.cellAt_put]
    by_cases hcr : c.region = r
    · by_cases hlt : r < s.cells.size
      · simp [hcr, hlt, hc.1 hlt]
      · have : ¬r < t.cells.size := fun h' => hlt (hc.2 h')
        simp [hcr, hlt, this]
    · simp only [hcr, ↓reduceIte]; exact h.reads c hR

/-- Run in region `r`, `m` sees only region `r` and the bindings `R`, and replaces region `r`. -/
def Local (r : Nat) (R : Addr → Prop) {α : Type} (m : M W α) : Prop :=
  ∀ s t a s', Sees r R s t → m s = .ok a s' → ∃ H C, s' = s.put r H C ∧ m t = .ok a (t.put r H C)

section local_

variable {r : Nat} {R : Addr → Prop}

/-- A successful step local to an allocation region retains checked root
absence without a host promise. -/
theorem Local.rootOwnAbsent_of_ok {α : Type} {m : M W α} {s t : State W} {v : α}
    {key : PropertyKey} (frame : Local r R m) (region : s.region = r) (nonzero : r ≠ 0)
    (run : m s = .ok v t) (absent : s.RootOwnAbsent key) : t.RootOwnAbsent key := by
  have sees : Sees r R s s := ⟨region, region, rfl, rfl, fun _ _ => rfl⟩
  obtain ⟨H, C, rfl, _⟩ := frame s s v t sees run
  obtain ⟨root, atRoot, rootProto, noView, missing⟩ := absent
  have outside : objectProto.region ≠ r := Ne.symm nonzero
  exact ⟨root, by simp only [State.objAt_put, outside, ↓reduceIte, atRoot], rootProto, noView, missing⟩

/-- A successful write that changes an object outside the running region rules
out locality, even if the computation may read arbitrary binding cells. -/
theorem not_local_of_foreign_object_change {α : Type} {m : M W α} {s t : State W} {a : Addr} {v : α}
    (region : s.region = r) (run : m s = .ok v t) (foreign : a.region ≠ r)
    (changed : t.objAt a ≠ s.objAt a) : ¬Local r R m := by
  intro localStep
  have sees : Sees r R s s := ⟨region, region, rfl, rfl, fun _ _ => rfl⟩
  obtain ⟨h, c, eq, _⟩ := localStep s s v t sees run
  apply changed
  rw [eq, State.objAt_put, ite_eq_right foreign]

theorem Local.same {s t : State W} (h : Sees r R s t) : ∃ H C, s = s.put r H C ∧ t = t.put r H C :=
  ⟨s.heap[r]?.getD #[], s.cells[r]?.getD #[], by simp only [State.put, set!_same rfl], by
    simp only [State.put, h.heap, h.cells, set!_same rfl]⟩

/-- A computation that ends well without changing the state, with a value that depends on what it sees. -/
theorem Local.of_view {α : Type} {m : M W α}
    (h : ∀ s t a s', Sees r R s t → m s = .ok a s' → s' = s ∧ m t = .ok a t) : Local r R m := by
  intro s t a s' hst hm
  obtain ⟨hs', hmt⟩ := h s t a s' hst hm
  obtain ⟨H, C, hs, ht⟩ := Local.same hst
  exact ⟨H, C, hs'.trans hs, ht ▸ hmt⟩

theorem local_pure {α : Type} (a : α) : Local r R (pure a : M W α) :=
  Local.of_view fun _ _ _ _ _ h => by
    cases h; exact ⟨rfl, rfl⟩

theorem local_throwErr {α : Type} (k : ErrorKind) (msg : String) :
    Local r R (throwErr k msg : M W α) := fun _ _ _ _ _ h => by cases h

theorem local_unknown {α : Type} (why : String) : Local r R (unknown why : M W α) :=
  fun _ _ _ _ _ h => by cases h

theorem local_outOfFuel {α : Type} : Local r R (outOfFuel : M W α) := fun _ _ _ _ _ h => by cases h

theorem local_lift {α : Type} (x : Except Abort α) : Local r R (lift x : M W α) := by
  rcases x with (_ | _) | a
  · exact local_throwErr _ _
  · exact local_unknown _
  · exact local_pure a

/-- `m`, then `f` of what it gave. `f` need only be local for the values `m` can give in region `r`. -/
theorem Local.bind {α β : Type} {m : M W α} {f : α → M W β} (hm : Local r R m)
    (hf : ∀ a, (∃ s s', s.region = r ∧ m s = .ok a s') → Local r R (f a)) :
    Local r R (m >>= f) := by
  intro s t b s'' hst h
  obtain ⟨a, s1, hm1, hf1⟩ := bind_ok h
  obtain ⟨H, C, hs1, hmt⟩ := hm s t a s1 hst hm1
  subst hs1
  obtain ⟨H', C', hs'', hft⟩ := hf a ⟨s, _, hst.region, hm1⟩ _ _ b s'' (hst.put H C) hf1
  refine ⟨H', C', by rw [hs'', State.put_put], ?_⟩
  show
    (match m t with
        | .ok a s' => f a s'
        | .throw v s' => .throw v s'
        | .unknown why s' => .unknown why s'
        | .fuel => .fuel
        | .violated promise => .violated promise :
        Res W β) =
      _
  rw [hmt]
  exact hft.trans (by rw [State.put_put])

theorem Local.bind' {α β : Type} {m : M W α} {f : α → M W β} (hm : Local r R m)
    (hf : ∀ a, Local r R (f a)) : Local r R (m >>= f) :=
  hm.bind fun a _ => hf a

theorem Local.seq {α β : Type} {m : M W α} {k : M W β} (hm : Local r R m) (hk : Local r R k) :
    Local r R (m >>= fun _ => k) :=
  hm.bind' fun _ => hk

theorem local_getNonProxyObj {a : Addr} (ha : a.region = r) : Local r R (getNonProxyObj a : M W Obj) := by
  refine Local.of_view fun s t o s' hst h => ?_
  obtain ⟨present, ordinary, rfl⟩ := getNonProxyObj_ok h
  exact ⟨rfl, by simp [getNonProxyObj, ← hst.objAt ha, present, ordinary]⟩

/-- A step that looks at the state: local if what it does depends only on what region `r` sees. -/
theorem local_getState_bind {α : Type} {g : State W → M W α}
    (h : ∀ s t, Sees r R s t → g s = g t ∧ Local r R (g s)) : Local r R (getState >>= g) := by
  intro s t a s' hst hm
  change g s s = _ at hm
  obtain ⟨heq, hl⟩ := h s t hst
  obtain ⟨H, C, hs', ht⟩ := hl s t a s' hst hm
  exact
    ⟨H, C, hs', by
      change g t t = _; rw [← heq]; exact ht⟩

theorem local_readVar {env : Env} {x : Name}
    (hx : ∀ c, env.vars.lookup x = some c → R c ∨ c.region = r) :
    Local r R (readVar env x : M W Val) := by
  unfold readVar
  cases hl : env.vars.lookup x with
  | none => exact local_throwErr _ _
  | some c =>
    refine local_getState_bind fun s t hst => ⟨by simp only [hst.cellAt (hx c hl)], ?_⟩
    split
    · exact local_pure _
    · intro _ _ _ _ _ h
      exact (Error.raiseNative_ne_ok _ _ _ _ _ h).elim
    · cases W.errorRealm <;> intro _ _ _ _ _ h <;> cases h

theorem newCell_region {b : Binding} {s s' : State W} {a : Addr} (h : newCell b s = .ok a s') :
    a.region = s.region := by
  unfold newCell at h
  split at h
  · cases h; rfl
  · cases h

theorem State.with_heap (s : State W) (r : Nat) (H : Array Obj) :
    ({ s with heap := s.heap.set! r H } : State W) = s.put r H (s.cells[r]?.getD #[]) := by
  unfold State.put; rw [set!_same rfl]

theorem State.with_cells (s : State W) (r : Nat) (C : Array Binding) :
    ({ s with cells := s.cells.set! r C } : State W) = s.put r (s.heap[r]?.getD #[]) C := by
  unfold State.put; rw [set!_same rfl]

theorem local_alloc (o : Obj) : Local r R (alloc o : M W Addr) := by
  intro s t a s' hst h
  unfold alloc at h ⊢
  cases hh : s.heap[s.region]? with
  | none =>
    rw [hh] at h; cases h
  | some objs =>
    rw [hh] at h
    cases h
    have ht : t.heap[t.region]? = some objs := by rw [hst.region', ← hst.heap, ← hst.region, hh]
    rw [ht]
    refine ⟨objs.push o, s.cells[r]?.getD #[], ?_, ?_⟩
    · rw [State.with_heap, hst.region]
    · show Res.ok _ { t with heap := t.heap.set! t.region (objs.push o) } = _
      rw [State.with_heap, hst.region', hst.region, hst.cells]

theorem local_newCell (b : Binding) : Local r R (newCell b : M W Addr) := by
  intro s t a s' hst h
  unfold newCell at h ⊢
  cases hh : s.cells[s.region]? with
  | none =>
    rw [hh] at h; cases h
  | some bs =>
    rw [hh] at h
    cases h
    have ht : t.cells[t.region]? = some bs := by rw [hst.region', ← hst.cells, ← hst.region, hh]
    rw [ht]
    refine ⟨s.heap[r]?.getD #[], bs.push b, ?_, ?_⟩
    · rw [State.with_cells, hst.region]
    · show Res.ok _ { t with cells := t.cells.set! t.region (bs.push b) } = _
      rw [State.with_cells, hst.region', hst.region, hst.heap]

theorem modify_eq_set! {α : Type} [Inhabited α] (xs : Array α) (i : Nat) (f : α → α) (d : α) :
    xs.modify i f = xs.set! i (f (xs[i]?.getD d)) := by
  refine Array.ext_getElem? fun j => ?_
  rw [Array.getElem?_modify, set!_getElem?]
  by_cases hij : i = j
  · subst hij
    by_cases hlt : i < xs.size
    · simp [hlt]
    · simp [hlt]
  · simp [hij]

theorem local_modifyObj {a : Addr} (ha : a.region = r) (f : Obj → Obj) :
    Local r R (modifyObj a f : M W Unit) := by
  intro s t u s' hst h
  unfold modifyObj at h ⊢
  cases h
  refine ⟨(s.heap[r]?.getD #[]).modify a.index f, s.cells[r]?.getD #[], ?_, ?_⟩
  · rw [modify_eq_set! _ _ _ #[], ha, State.with_heap]
  · rw [modify_eq_set! _ _ _ #[], ha, State.with_heap, hst.heap, hst.cells]

theorem local_initializeObj {a : Addr} (ha : a.region = r) (f : Obj → Obj) :
    Local r R (initializeObj a f : M W Unit) := by
  intro s t u s' hst run
  rw [show initializeObj a f s = modifyObj a f s from by simp [initializeObj, ha, hst.region]] at run
  rw [show initializeObj a f t = modifyObj a f t from by simp [initializeObj, ha, hst.region']]
  exact local_modifyObj ha f s t u s' hst run

theorem local_writeObj {a : Addr} (ha : a.region = r) (f : Obj → Obj) :
    Local r R (writeObj a f : M W Unit) := by
  intro s t u s' hst h
  have guard : t.rootWriteViolation a f = s.rootWriteViolation a f := by
    simp [State.rootWriteViolation, hst.objAt ha]
  unfold writeObj at h ⊢
  rw [guard]
  generalize (W.sealedBy a).orElse (fun _ => s.rootWriteViolation a f) = violation at h ⊢
  cases violation with
  | some promise => cases h
  | none => exact local_modifyObj ha (Obj.withWrite f) s t u s' hst h

theorem local_setCell {c : Addr} (hc : c.region = r) (v : Val) :
    Local r R (setCell c v : M W Unit) := by
  intro s t u s' hst h
  unfold setCell at h ⊢
  cases h
  refine
    ⟨s.heap[r]?.getD #[], (s.cells[r]?.getD #[]).modify c.index fun b => { b with value := some v },
      ?_, ?_⟩
  · rw [modify_eq_set! _ _ _ #[], hc, State.with_cells]
  · rw [modify_eq_set! _ _ _ #[], hc, State.with_cells, hst.heap, hst.cells]

theorem local_defineOwn {a : Addr} (ha : a.region = r) (k : PropertyKey) (d : Desc) :
    Local r R (defineOwn a k d : M W Unit) := by
  unfold defineOwn defineOwnWith
  refine (local_getNonProxyObj ha).bind' fun o => ?_
  split
  · exact local_throwErr _ _
  split
  · exact local_unknown _
  split
  · exact local_unknown _
  · refine (local_lift _).bind' fun p => ?_
    split
    · exact local_writeObj ha _
    · exact local_throwErr _ _

theorem local_newCells :
    ∀ (bs : List (Name × Binding)), Local r R (newCells bs : M W (List (Name × Addr)))
  | [] => local_pure _
  | (_, b) :: rest => by
    unfold newCells
    exact (local_newCell b).bind' fun _ => (local_newCells rest).bind' fun _ => local_pure _

theorem local_declare (env : Env) (bs : List (Name × Binding)) :
    Local r R (declare env bs : M W Env) := by
  unfold declare
  exact (local_newCells bs).bind' fun _ => local_pure _

theorem local_selfScope (env : Env) (self : Bool) (x : Name) :
    Local r R (selfScope env self x : M W Env) := by
  unfold selfScope
  split
  · exact local_declare _ _
  · exact local_pure _

/-- The binding `selfScope` makes for the name is in the region it ran in. -/
theorem selfScope_lookup {env env' : Env} {x : Name} {s s' : State W}
    (h : selfScope env true x s = .ok env' s') :
    ∃ c, env'.vars.lookup x = some c ∧ c.region = s.region := by
  unfold selfScope at h
  simp only [ite_true] at h
  unfold declare at h
  obtain ⟨frame, t, hf, h⟩ := bind_ok h
  unfold newCells at hf
  obtain ⟨c, t1, hc, hf⟩ := bind_ok hf
  unfold newCells at hf
  cases hf
  cases h
  exact ⟨c, by simp, newCell_region hc⟩

theorem local_initVar {env : Env} {x : Name} (hx : ∀ c, env.vars.lookup x = some c → c.region = r)
    (v : Val) : Local r R (initVar env x v : M W Unit) := by
  unfold initVar
  split
  · rename_i c hc
    exact local_setCell (hx c hc) v
  · exact local_unknown _

theorem local_writeVar {env : Env} {x : Name} (hx : ∀ c, env.vars.lookup x = some c → c.region = r)
    (v : Val) : Local r R (writeVar env x v : M W Unit) := by
  unfold writeVar
  cases hl : env.vars.lookup x with
  | none => exact local_throwErr _ _
  | some
    c =>
    refine local_getState_bind fun s t hst => ⟨by simp only [hst.cellAt (Or.inr (hx c hl))], ?_⟩
    split
    · exact local_setCell (hx c hl) v
    · exact local_throwErr _ _
    · exact local_throwErr _ _

theorem local_makeFunc (env : Env) (f : Func) (displayName : DisplayName := f.display) :
    Local r R (makeFunc env f displayName : M W Val) := by
  unfold makeFunc
  refine (local_selfScope env f.self f.name).bind fun env1 ⟨s1, s1', hr1, h1⟩ => ?_
  refine (local_alloc _).bind fun a ⟨s2, s2', hr2, h2⟩ => ?_
  have ha : a.region = r := (alloc_region h2).trans hr2
  refine Local.bind' ?_ fun _ => Local.bind' ?_ fun _ => local_pure _
  · split
    · unfold addPrototype
      exact (local_alloc _).bind' fun _ => local_initializeObj ha _
    · exact local_pure _
  · unfold initSelf
    split
    · rename_i hself
      rw [hself] at h1
      obtain ⟨c, hc, hcr⟩ := selfScope_lookup h1
      exact
        local_initVar
          (fun c' hc' => by
            rw [hc] at hc'; cases hc'; exact hcr.trans hr1)
          _
    · exact local_pure _

theorem local_makeClassMethod (env : Env) (home : Addr) (key : PropertyKey) (affix : String)
    (f : Func) : Local r R (makeClassMethod env home key affix f : M W Val) := by
  cases key with
  | str => exact local_makeFunc _ f _
  | symbol id =>
    cases id with
    | wellKnown => exact local_makeFunc _ f _
    | registered | fresh => exact local_unknown _

theorem local_evalExpr_str (n : Nat) (env : Env) (key : JSString) :
    Local r R (evalExpr n env (.str key) : M W Val) := by
  cases n with
  | zero => exact local_outOfFuel
  | succ n => exact local_pure _

theorem local_evalMembers_plain (n : Nat) (env : Env) (proto c : Addr) (ms : List ClassMember)
    (h : plainClassMembers ms = true) (hp : proto.region = r) (hc : c.region = r) :
    Local r R (evalMembers n env proto c ms : M W (List (Bool × PropertyKey))) := by
  induction n generalizing ms with
  | zero => exact local_outOfFuel
  | succ n ih =>
    cases ms with
    | nil => exact local_pure _
    | cons m ms =>
      cases m <;> try simp only [plainClassMembers, Bool.false_eq_true] at h
      all_goals
        rename_i static k f
        cases k <;> simp only [plainClassMembers, Bool.false_eq_true] at h
      all_goals
        unfold evalMembers
        refine (local_evalExpr_str n env _).bind' fun key => ?_
        refine (local_lift _).bind' fun name => ?_
        refine (local_makeClassMethod env _ name _ f).bind' fun value => ?_
        refine (local_defineOwn ?_ name _).bind' fun _ => ?_
        · cases static <;> assumption
        · exact (local_pure _).bind' fun field => (ih ms h).bind' fun _ => local_pure _

theorem local_evalMembers_literal (n : Nat) (env : Env) (proto c : Addr) (ms : List ClassMember)
    (h : literalClassMembers ms = true) (hp : proto.region = r) (hc : c.region = r) :
    Local r R (evalMembers n env proto c ms : M W (List (Bool × PropertyKey))) := by
  induction n generalizing ms with
  | zero => exact local_outOfFuel
  | succ n ih =>
    cases ms with
    | nil => exact local_pure _
    | cons m ms =>
      cases m with
      | field static k
        init =>
        cases k <;> simp only [literalClassMembers, Bool.false_eq_true] at h
        unfold evalMembers
        refine (local_evalExpr_str n env _).bind' fun _ => ?_
        refine (local_lift _).bind' fun _ => ?_
        exact (local_pure _).bind' fun _ => (ih ms h).bind' fun _ => local_pure _
      | method static k f
      | getter static k f
      | setter static k
        f =>
        cases k <;> simp only [literalClassMembers, Bool.false_eq_true] at h
        unfold evalMembers
        refine (local_evalExpr_str n env _).bind' fun _ => ?_
        refine (local_lift _).bind' fun name => ?_
        refine (local_makeClassMethod env _ name _ f).bind' fun _ => ?_
        refine (local_defineOwn ?_ name _).bind' fun _ => ?_
        · cases static <;> assumption
        · exact (local_pure _).bind' fun _ => (ih ms h).bind' fun _ => local_pure _
      | staticBlock _ => simp [literalClassMembers] at h

/-- Once the parents are known, a class with plain members allocates locally.
The constructor body is deferred. The caller proves locality of the self binding. -/
theorem local_finishDerived_plain (n : Nat) (env : Env) (name : DisplayName) (self : Bool)
    (members : List ClassMember) (parents : Addr × Option Addr)
    (ctor : Option (List Stmt × SuperCall × Func)) (h : plainClassMembers members = true)
    (selfLocal : ∀ v, Local r R (initSelf env self name.spelling v : M W Unit)) :
    Local r R (finishDerived (evalMembers n) env name self members parents ctor : M W Val) := by
  unfold finishDerived
  simp only [plainClassMembers_fieldInits h, List.zip_nil_right, List.filterMap_nil,
    List.isEmpty_nil]
  refine (local_alloc _).bind fun proto ⟨s1, s1', hr1, h1⟩ => ?_
  have hp : proto.region = r := (alloc_region h1).trans hr1
  refine (local_alloc _).bind fun c ⟨s2, s2', hr2, h2⟩ => ?_
  have hc : c.region = r := (alloc_region h2).trans hr2
  refine (local_initializeObj hp _).bind' fun _ => ?_
  refine (local_evalMembers_plain n env proto c members h hp hc).bind' fun _ => ?_
  refine (local_pure ()).bind' fun _ => ?_
  exact (selfLocal (.obj c)).bind' fun _ => (local_pure ()).bind' fun _ => local_pure _

end local_

/-! ## An expression that only allocates is local -/

/-- Every binding that the names `N` find in `env` is in region `r` or among `R`. -/
def Within (r : Nat) (R : Addr → Prop) (env : Env) (N : List Name) : Prop :=
  ∀ z ∈ N, ∀ c, env.vars.lookup z = some c → R c ∨ c.region = r

theorem selfScope_within {r : Nat} {R : Addr → Prop} {env env' : Env} {self : Bool} {name : Name}
    {s s' : State W} (hr : s.region = r) (h : selfScope env self name s = .ok env' s')
    {names : List Name} (hw : Within r R env names) : Within r R env' names := by
  cases self with
  | false =>
    simp [selfScope] at h
    cases h
    exact hw
  | true =>
    unfold selfScope at h
    simp only [ite_true] at h
    unfold declare at h
    obtain ⟨frame, t, hf, h⟩ := bind_ok h
    unfold newCells at hf
    obtain ⟨a, t1, ha, hf⟩ := bind_ok hf
    unfold newCells at hf
    cases hf
    cases h
    intro x hx c hc
    by_cases hname : x = name
    · subst x
      simp at hc
      subst c
      exact Or.inr ((newCell_region ha).trans hr)
    · apply hw x hx c
      have hne : (x == name) = false := by simpa using hname
      simpa [List.lookup_cons, hne] using hc

theorem local_evalStaticInitializers {r : Nat} {R : Addr → Prop} (n : Nat) (env : Env)
    (target : Addr)
    (ih :
      ∀ env e,
        e.allocOnly = true → Within r R env e.readsNow → Local r R (evalExpr n env e : M W Val))
    (plan : List (Option PropertyKey × Expr))
    (h : ∀ step ∈ plan, step.2.allocOnly = true ∧ Within r R env step.2.readsNow)
    (ha : target.region = r) :
    Local r R (evalStaticInitializers (evalExpr n env) target plan : M W Unit) := by
  induction plan with
  | nil => exact local_pure _
  | cons step rest ihPlan =>
    obtain ⟨key, init⟩ := step
    unfold evalStaticInitializers
    refine
      (ih env init (h (key, init) (by simp)).1 (h (key, init) (by simp)).2).bind' fun value => ?_
    refine Local.bind' ?_ fun _ => ihPlan (fun step hs => h step (by simp [hs]))
    cases key with
    | none => exact local_pure _
    | some key => exact local_defineOwn ha key _

theorem allocOnly_local (r : Nat) (R : Addr → Prop) (n : Nat) :
    (∀ env e,
        e.allocOnly = true → Within r R env e.readsNow → Local r R (evalExpr n env e : M W Val)) ∧
      (∀ env es,
        allocOnlyAll es = true →
          Within r R env (readsNowAll es) → Local r R (evalArgs n env es : M W (List Val))) ∧
      (∀ env a ps,
        allocOnlyProps ps = true →
          Within r R env (readsNowProps ps) →
          a.region = r → Local r R (evalProps n env a ps : M W Unit)) := by
  induction n with
  | zero =>
    refine ⟨fun env e _ _ => ?_, fun env es _ _ => ?_, fun env a ps _ _ _ => ?_⟩
    · unfold evalExpr; exact local_outOfFuel
    · unfold evalArgs; exact local_outOfFuel
    · unfold evalProps; exact local_outOfFuel
  | succ n ih =>
    obtain ⟨ihE, ihA, ihP⟩ := ih
    refine ⟨fun env e he hw => ?_, fun env es he hw => ?_, fun env a ps he hw ha => ?_⟩
    · cases e <;> try simp only [Expr.allocOnly, Bool.false_eq_true] at he
      all_goals try unfold evalExpr
      case undef | null | bool | num | str | host | this => exact local_pure _
      case regexp data =>
        exact (local_alloc (regexpObject data)).bind' fun a => local_pure (Val.obj a)
      case binary op a
        b =>
        change Local r R (evalExpr (n + 1) env (.binary op a b) : M W Val)
        rcases evalExpr_literalArithmetic (W := W) (n + 1) env _ he with hf | ⟨x, hx⟩
        · rw [hf]; exact local_outOfFuel
        · rw [hx]; exact local_pure _
      case seq a b =>
        change Local r R (evalExpr (n + 1) env (.seq a b) : M W Val)
        rcases evalExpr_padded (W := W) (n + 1) env _ he with ⟨_, hf⟩ | ⟨_, hv⟩
        · rw [hf]; exact local_outOfFuel
        · rw [hv]; exact local_pure _
      case var x => exact local_readVar (hw x (by simp [Expr.readsNow]))
      case unary op operand =>
        simp only [Bool.and_eq_true] at he
        obtain ⟨hop, ha⟩ := he
        change Local r R (evalExpr (n + 1) env (.unary op operand) : M W Val)
        rw [evalExpr_localUnary hop]
        exact (ihE env operand ha hw).bind' fun _ => local_lift _
      case func f => exact local_makeFunc env f
      case obj props =>
        refine (local_alloc _).bind fun a ⟨s, s', hr, h⟩ => ?_
        exact
          (ihP env a props he (by simpa [Expr.readsNow] using hw) ((alloc_region h).trans hr)).bind'
            fun _ => local_pure _
      case cls name self ctor
        members =>
        refine (local_selfScope env self name.spelling).bind fun env1 ⟨s1, s1', hr1, h1⟩ => ?_
        refine (local_alloc _).bind fun proto ⟨s2, s2', hr2, h2⟩ => ?_
        have hp : proto.region = r := (alloc_region h2).trans hr2
        refine (local_alloc _).bind fun c ⟨s3, s3', hr3, h3⟩ => ?_
        have hc : c.region = r := (alloc_region h3).trans hr3
        refine (local_initializeObj hp _).bind' fun _ => ?_
        refine
          (local_evalMembers_literal n env1 proto c members (allocOnlyClassMembers_literal he) hp
                hc).bind'
            fun keys => ?_
        refine (local_modifyObj hc _).bind' fun _ => ?_
        refine Local.bind' ?_ fun _ => ?_
        · unfold initSelf
          split
          · rename_i hself
            rw [hself] at h1
            obtain ⟨cell, hl, hr⟩ := selfScope_lookup h1
            exact
              local_initVar
                (fun cell' hl' => by
                  rw [hl] at hl'; cases hl'; exact hr.trans hr1)
                _
          · exact local_pure _
        · have hw1 : Within r R env1 (readsNowClassMembers members) :=
            selfScope_within hr1 h1 (by simpa [Expr.readsNow] using hw)
          refine (local_evalStaticInitializers n _ c ihE _ ?_ hc).bind' fun _ => local_pure _
          intro step hs
          obtain ⟨ha, reads⟩ := staticInitializers_allocOnly he keys hs
          exact ⟨ha, fun x hx => hw1 x (reads x hx)⟩
      case arr elems =>
        exact
          (ihA env elems he (by simpa [Expr.readsNow] using hw)).bind' fun _ =>
            (local_alloc _).bind' fun _ => local_pure _
    · cases es with
      | nil =>
        unfold evalArgs; exact local_pure _
      | cons e es =>
        simp only [allocOnlyAll, Bool.and_eq_true] at he
        simp only [evalArgs, Expr.argument_of_allocOnly he.1, Bool.false_eq_true, ↓reduceIte]
        exact
          (ihE env e he.1 fun z hz => hw z (by simp [readsNowAll, hz])).bind' fun _ =>
            (local_pure _).bind' fun _ =>
              (ihA env es he.2 fun z hz => hw z (by simp [readsNowAll, hz])).bind' fun _ =>
                local_pure _
    · cases ps with
      | nil =>
        unfold evalProps; exact local_pure _
      | cons p ps =>
        cases p with
        | init k
          v =>
          simp only [allocOnlyProps, Bool.and_eq_true] at he
          unfold evalProps
          refine
            (ihE env k (Expr.allocOnly_of_propertyKey he.1.1) fun z hz =>
              hw z (by simp [readsNowProps, hz])).bind' fun _ => ?_
          refine (local_lift _).bind' fun name => ?_
          refine
            (ihE env v he.1.2 fun z hz => hw z (by simp [readsNowProps, hz])).bind' fun _ => ?_
          exact
            (local_defineOwn ha name _).bind' fun _ =>
              ihP env a ps he.2 (fun z hz => hw z (by simp [readsNowProps, hz])) ha
        | method k f =>
          cases k <;> simp only [allocOnlyProps, Bool.false_eq_true] at he
          rename_i key
          unfold evalProps
          refine (local_evalExpr_str n env key).bind' fun _ => (local_lift _).bind' fun name => ?_
          refine
            (local_makeClassMethod env a name "" f).bind' fun _ =>
              (local_defineOwn ha name _).bind' fun _ => ?_
          exact ihP env a ps he (by simpa [readsNowProps] using hw) ha
        | getter
        | setter
        | proto
        | spread => simp only [allocOnlyProps, Bool.false_eq_true] at he

/-- **A declaration whose initializer only allocates is local**: run in region `r`, it sees region `r` and the
bindings of the names its initializer reads, and changes region `r`, when its own binding is in region `r`. -/
theorem decl_local {r : Nat} {R : Addr → Prop} {e : Expr} (he : e.allocOnly = true) (n : Nat)
    (env : Env) (kind : DeclKind) (x : Name) (hw : Within r R env e.readsNow)
    (hx : ∀ c, env.vars.lookup x = some c → c.region = r) :
    Local r R (execStmt n env (.decl kind x e) : M W Flow) := by
  cases n with
  | zero =>
    unfold execStmt; exact local_outOfFuel
  | succ n =>
    cases kind <;> unfold execStmt
    case var =>
      exact
        ((allocOnly_local r R n).1 env e he hw).bind' fun v =>
          (local_writeVar hx v).bind' fun _ => local_pure _
    all_goals
      exact
        ((allocOnly_local r R n).1 env e he hw).bind' fun v =>
          (local_initVar hx v).bind' fun _ => local_pure _

theorem local_makeOpaque (code part : Nat) (cells : List (Option Addr)) (name : DisplayName)
    (length : Nat) (constructor : Bool) :
    Local r R (makeOpaque code part cells name length constructor : M W Val) := by
  unfold makeOpaque
  refine (local_alloc _).bind fun a ⟨s, s', hr, h⟩ => ?_
  have ha : a.region = r := (alloc_region h).trans hr
  refine Local.bind' ?_ fun _ => local_pure _
  split
  · unfold addPrototype
    exact (local_alloc _).bind' fun _ => local_initializeObj ha _
  · exact local_pure _

theorem local_initClosures {env : Env} (code : Nat) (cells : List (Option Addr)) :
    ∀ (decls : List (Name × DeclKind)) (fns : List (String × Nat × Bool)) (part : Nat),
      (∀ x ∈ decls.map (·.1), ∀ c, env.vars.lookup x = some c → c.region = r) →
        Local r R (initClosures code cells env decls fns part : M W Unit)
  | [], [], _, _ => by
    unfold initClosures; exact local_pure _
  | [], _ :: _, _, _ => by
    unfold initClosures; exact local_unknown _
  | _ :: _, [], _, _ => by
    unfold initClosures; exact local_unknown _
  | (x, kind) :: decls, (name, length, constructor) :: fns, part, h => by
    unfold initClosures
    refine
      (local_makeOpaque _ _ _ _ _ _).bind' fun v =>
        Local.bind' ?_ fun _ =>
          local_initClosures code cells decls fns (part + 1) fun y hy =>
            h y (List.mem_cons_of_mem _ hy)
    split
    · exact local_writeVar (h x List.mem_cons_self) v
    · exact local_initVar (h x List.mem_cons_self) v

/-- **An opaque statement that only makes functions is local**: run in region `r`, it sees only region `r` and
changes region `r`, when the bindings it declares are in region `r`. -/
theorem closures_local {r : Nat} {R : Addr → Prop} (n : Nat) (env : Env) (code : Nat)
    (decls : List (Name × DeclKind)) (funs : List OpaqueHoist) (free : List Name)
    (fns : List (String × Nat × Bool))
    (hx : ∀ x ∈ decls.map (·.1), ∀ c, env.vars.lookup x = some c → c.region = r) :
    Local r R (execStmt n env (.opaque code decls funs free (.closures fns)) : M W Flow) := by
  cases n with
  | zero =>
    unfold execStmt; exact local_outOfFuel
  | succ n =>
    unfold execStmt
    exact (local_initClosures code _ decls fns _ hx).bind' fun _ => local_pure _

/-! ## Two units commute -/

/-- `B` can run before `A`: whenever `A` then `B` ends well, `B` then `A` ends well in the same state, each with the
same value. -/
def Commute {α β : Type} (A : M W α) (B : M W β) : Prop :=
  ∀ s u s' a b, A s = .ok a u → B u = .ok b s' → ∃ u', B s = .ok b u' ∧ A u' = .ok a s'

theorem bind_of_ok {α β : Type} {m : M W α} {f : α → M W β} {s s' : State W} {a : α}
    (h : m s = .ok a s') : (m >>= f) s = f a s' := by
  show
    (match m s with
        | .ok a s' => f a s'
        | .throw v s' => .throw v s'
        | .unknown why s' => .unknown why s'
        | .fuel => .fuel
        | .violated promise => .violated promise :
        Res W β) =
      _
  rw [h]

theorem inRegion_ok_state {α : Type} {id : Nat} {m : M W α} {s s' : State W} {f : α}
    (h : inRegion id m s = .ok f s') :
    ∃ u, m { s with region := id + 1 } = .ok f u ∧ s' = { u with region := 0 } := by
  unfold inRegion at h
  obtain ⟨_, t0, h0, h⟩ := bind_ok h
  cases h0
  obtain ⟨f', t1, h1, h⟩ := bind_ok h
  obtain ⟨_, t2, h2, h⟩ := bind_ok h
  cases h2
  cases h
  exact ⟨t1, h1, rfl⟩

theorem inRegion_of {α : Type} {id : Nat} {m : M W α} {s u : State W} {f : α}
    (h : m { s with region := id + 1 } = .ok f u) :
    inRegion id m s = .ok f { u with region := 0 } := by
  unfold inRegion
  change
    (m >>= fun a => (modifyState (fun s : State W => { s with region := 0 }) >>= fun _ => pure a))
        { s with region := id + 1 } =
      _
  rw [bind_of_ok h]
  rfl

theorem runUnit_ok {n id : Nat} {env : Env} {st : Stmt} {s s' : State W} {f : Flow}
    (h : runUnit n env id st s = .ok f s') :
    ∃ u, execStmt n env st { s with region := id + 1 } = .ok f u ∧ s' = { u with region := 0 } :=
  inRegion_ok_state h

theorem runUnit_of {n id : Nat} {env : Env} {st : Stmt} {s u : State W} {f : Flow}
    (h : execStmt n env st { s with region := id + 1 } = .ok f u) :
    runUnit n env id st s = .ok f { u with region := 0 } :=
  inRegion_of h

theorem Sees.symm {r : Nat} {R : Addr → Prop} {s t : State W} (h : Sees r R s t) : Sees r R t s :=
  ⟨h.region', h.region, h.heap.symm, h.cells.symm, fun c hc => (h.reads c hc).symm⟩

theorem Sees.refl {r : Nat} {R : Addr → Prop} {s : State W} (h : s.region = r) : Sees r R s s :=
  ⟨h, h, rfl, rfl, fun _ _ => rfl⟩

/-- A state that another region's replacement made sees region `r` as before. -/
theorem Sees.put_other {r q : Nat} {R : Addr → Prop} {s : State W} (hq : q ≠ r)
    (hR : ∀ c, R c → c.region ≠ q) (H : Array Obj) (C : Array Binding) (k : Nat) (hk : k = r) :
    Sees r R { s.put q H C with region := k } { s with region := k } := by
  subst hk
  refine ⟨rfl, rfl, ?_, ?_, fun c hc => ?_⟩
  · show (s.heap.set! q H)[k]? = s.heap[k]?
    rw [set!_getElem?]; simp [hq]
  · show (s.cells.set! q C)[k]? = s.cells[k]?
    rw [set!_getElem?]; simp [hq]
  · show (s.put q H C).cellAt c = s.cellAt c
    rw [State.cellAt_put]; simp [hR c hc]

/-- The observations of a computation that can also inspect specific foreign objects.
Object and binding addresses index separate stores. -/
structure SeesObjects (r : Nat) (cells objects : Addr → Prop) (s t : State W) : Prop
    extends Sees r cells s t where
  objectsAgree : ∀ a, objects a → s.objAt a = t.objAt a

/-- A successful computation reads its footprint and replaces only its allocation region.
Completion and the order of exceptions require separate proofs. -/
def LocalWithObjects (r : Nat) (cells objects : Addr → Prop) (m : M W α) : Prop :=
  ∀ s t a s', SeesObjects r cells objects s t → m s = .ok a s' →
    ∃ H C, s' = s.put r H C ∧ m t = .ok a (t.put r H C)

theorem Local.withObjects (h : Local r cells (m : M W α)) : LocalWithObjects r cells objects m :=
  fun s t a s' view => h s t a s' view.toSees

theorem SeesObjects.symm (h : SeesObjects r cells objects (s : State W) t) :
    SeesObjects r cells objects t s :=
  ⟨h.toSees.symm, fun a ha => (h.objectsAgree a ha).symm⟩

theorem SeesObjects.put_other {r q : Nat} {s : State W} (hq : q ≠ r)
    (hc : ∀ c, cells c → c.region ≠ q) (ho : ∀ a, objects a → a.region ≠ q)
    (H : Array Obj) (C : Array Binding) :
    SeesObjects r cells objects { s.put q H C with region := r } { s with region := r } := by
  refine ⟨Sees.put_other hq hc H C r rfl, fun a ha => ?_⟩
  change (s.put q H C).objAt a = s.objAt a
  simp [State.objAt_put, ho a ha]

/-- Inspecting the object itself reads that one heap record, including its descriptors.
Invoking a getter or following its prototype would need its own footprint. -/
theorem localWithObjects_getNonProxyObj (a : Addr) :
    LocalWithObjects r (fun _ => False) (· = a) (getNonProxyObj a : M W Obj) := by
  intro s t o s' view run
  have same := view.objectsAgree a rfl
  obtain ⟨H, C, hs, ht⟩ := Local.same view.toSees
  obtain ⟨present, ordinary, rfl⟩ := getNonProxyObj_ok run
  have other := same.symm.trans present
  exact ⟨H, C, hs, by rw [← ht]; simp [getNonProxyObj, other, ordinary]⟩

/-- Two successful computations commute if neither reads objects or bindings
in the region the other replaces. Both can inspect the same third object. -/
theorem localWithObjects_inRegion_commute {α β : Type} {i j : Nat} {a : M W α} {b : M W β}
    {R1 R2 O1 O2 : Addr → Prop} (hij : i ≠ j)
    (h1 : LocalWithObjects (i + 1) R1 O1 a) (h2 : LocalWithObjects (j + 1) R2 O2 b)
    (hR1 : ∀ c, R1 c → c.region ≠ j + 1) (hR2 : ∀ c, R2 c → c.region ≠ i + 1)
    (hO1 : ∀ o, O1 o → o.region ≠ j + 1) (hO2 : ∀ o, O2 o → o.region ≠ i + 1) :
    Commute (inRegion i a) (inRegion j b) := by
  intro s u s' fa fb ha hb
  have hne : i + 1 ≠ j + 1 := fun h => hij (by omega)
  obtain ⟨u0, hu0, rfl⟩ := inRegion_ok_state ha
  obtain ⟨v0, hv0, rfl⟩ := inRegion_ok_state hb
  obtain ⟨H1, C1, rfl, -⟩ := h1 _ _ fa u0 ⟨Sees.refl rfl, fun _ _ => rfl⟩ hu0
  -- `j` sees the same after `i` as before it
  obtain ⟨H2, C2, rfl, hj⟩ :=
    h2 _ { s with region := j + 1 } fb v0
      (SeesObjects.put_other hne hR2 hO2 H1 C1) hv0
  refine ⟨_, inRegion_of hj, ?_⟩
  -- and `i` sees the same after `j` as before it
  obtain ⟨H, C, hu, hi⟩ :=
    h1 { s with region := i + 1 } { s.put (j + 1) H2 C2 with region := i + 1 } fa _
      (SeesObjects.put_other (s := s) hne.symm hR1 hO1 H2 C2).symm hu0
  refine (inRegion_of hi).trans ?_
  have hh : s.heap.set! (i + 1) H1 = s.heap.set! (i + 1) H := congrArg State.heap hu
  have hc : s.cells.set! (i + 1) C1 = s.cells.set! (i + 1) C := congrArg State.cells hu
  simp only [State.put]
  rw [hh, hc, set!_comm s.heap hne, set!_comm s.cells hne]

/-- **Two local computations in different regions commute**, when neither reads a binding of the other's region. -/
theorem local_inRegion_commute {α β : Type} {i j : Nat} {a : M W α} {b : M W β}
    {R1 R2 : Addr → Prop} (hij : i ≠ j) (h1 : Local (i + 1) R1 a) (h2 : Local (j + 1) R2 b)
    (hR1 : ∀ c, R1 c → c.region ≠ j + 1) (hR2 : ∀ c, R2 c → c.region ≠ i + 1) :
    Commute (inRegion i a) (inRegion j b) :=
  localWithObjects_inRegion_commute (O1 := fun _ => False) (O2 := fun _ => False)
    hij h1.withObjects h2.withObjects hR1 hR2 (fun _ h => h.elim) (fun _ h => h.elim)

/-- **Two local units in different regions commute**, when neither reads a binding of the other's region. -/
theorem local_units_commute {n i j : Nat} {e1 e2 : Env} {st1 st2 : Stmt} {R1 R2 : Addr → Prop}
    (hij : i ≠ j) (h1 : Local (i + 1) R1 (execStmt n e1 st1 : M W Flow))
    (h2 : Local (j + 1) R2 (execStmt n e2 st2 : M W Flow)) (hR1 : ∀ c, R1 c → c.region ≠ j + 1)
    (hR2 : ∀ c, R2 c → c.region ≠ i + 1) :
    Commute (runUnit n e1 i st1 : M W Flow) (runUnit n e2 j st2) :=
  local_inRegion_commute hij h1 h2 hR1 hR2

/-! ## A unit that does nothing when it runs commutes with every unit

A function declaration, a `var` declaration without initializer and an opaque statement that declares only functions
do their work when the program is linked. -/

theorem runUnit_region (n id : Nat) (env : Env) (st : Stmt) (s : State W) (k : Nat) :
    runUnit n env id st { s with region := k } = runUnit n env id st s :=
  rfl

theorem runUnit_region_zero {n id : Nat} {env : Env} {st : Stmt} {s s' : State W} {f : Flow}
    (h : runUnit n env id st s = .ok f s') : s' = { s' with region := 0 } := by
  obtain ⟨u, _, rfl⟩ := runUnit_ok h
  rfl

def CommuteOn {α β : Type} (P : State W → Prop) (A : M W α) (B : M W β) : Prop :=
  ∀ s, P s → ∀ u s' a b, A s = .ok a u → B u = .ok b s' → ∃ u', B s = .ok b u' ∧ A u' = .ok a s'


/-- A successful swap from a state satisfying `P`. -/
theorem img_comm_on {α β : Type} {P X : State W → Prop} {A : M W α} {B : M W β}
    (hX : ∀ s, X s → P s) (hab : CommuteOn P A B) (hba : CommuteOn P B A) :
    Img B (Img A X) = Img A (Img B X) := by
  funext s'
  apply propext
  constructor
  · rintro ⟨u, b, ⟨s, a, hx, ha⟩, hb⟩
    obtain ⟨u', hb', ha'⟩ := hab s (hX s hx) u s' a b ha hb
    exact ⟨u', a, ⟨s, b, hx, hb'⟩, ha'⟩
  · rintro ⟨u, a, ⟨s, b, hx, hb⟩, ha⟩
    obtain ⟨u', ha', hb'⟩ := hba s (hX s hx) u s' b a hb ha
    exact ⟨u', b, ⟨s, a, hx, ha'⟩, hb'⟩

theorem img_comm {α β : Type} {A : M W α} {B : M W β} (hab : Commute A B) (hba : Commute B A)
    (X : State W → Prop) : Img B (Img A X) = Img A (Img B X) :=
  img_comm_on (P := fun _ => True) (fun _ _ => trivial) (fun s _ => hab s) (fun s _ => hba s)

/-- A unit can cross a block after a prefix establishes the condition for each successive swap. -/
theorem runUnits_pivot (n : Nat) (pre crossed suffix : List LinkedUnit) (pivot : LinkedUnit)
    (P : State W → Prop) (s s' : State W) (hprefix : ∀ t, runUnits n pre s = .ok () t → P t)
    (hkeep : ∀ u ∈ crossed, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t')
    (hcomm :
      ∀ u ∈ crossed,
        CommuteOn P (unitStep n pivot) (unitStep n u) ∧
          CommuteOn P (unitStep n u) (unitStep n pivot)) :
    runUnits n (pre ++ [pivot] ++ crossed ++ suffix) s = .ok () s' ↔
      runUnits n (pre ++ crossed ++ [pivot] ++ suffix) s = .ok () s' := by
  let step (X : State W → Prop) (u : LinkedUnit) := Img (unitStep n u) X
  have hfold :
    ∀ (us : List LinkedUnit) (X : State W → Prop),
      (∀ t, X t → P t) →
        (∀ u ∈ us, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t') →
        (∀ u ∈ us,
          CommuteOn P (unitStep n pivot) (unitStep n u) ∧
            CommuteOn P (unitStep n u) (unitStep n pivot)) →
        us.foldl step (step X pivot) = step (us.foldl step X) pivot := by
    intro us
    induction us with
    | nil =>
      intros; rfl
    | cons u us ih =>
      intro X hX hk hc
      obtain ⟨hab, hba⟩ := hc u List.mem_cons_self
      simp only [List.foldl_cons]
      rw [show step (step X pivot) u = step (step X u) pivot from img_comm_on hX hab hba]
      refine
        ih (step X u) ?_ (fun v hv => hk v (List.mem_cons_of_mem u hv)) fun v hv =>
          hc v (List.mem_cons_of_mem u hv)
      rintro t' ⟨t, f, ht, hrun⟩
      exact hk u List.mem_cons_self t t' f (hX t ht) hrun
  have hrun (us : List LinkedUnit) (t : State W) :
    runUnits n us s = .ok () t ↔ us.foldl step (· = s) t := by
    rw [← runUnits_img]
    exact ⟨fun h => ⟨s, rfl, h⟩, fun ⟨_, rfl, h⟩ => h⟩
  rw [hrun, hrun]
  simp only [List.foldl_append, List.foldl_cons, List.foldl_nil]
  rw [hfold crossed _ (fun t ht => hprefix t ((hrun pre t).2 ht)) hkeep hcomm]


end CoreJS

end
