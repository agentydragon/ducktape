module

public import EsmSplit.CoreJS.Modules.ProgramLink

@[expose] public section

/-!
# Local computations in allocation regions

A successful computation local to region `r` can read that region and a
specified set of foreign bindings. It replaces only region `r`. Two such
computations in distinct regions commute if neither reads the region the
other writes. These laws require success; they do not reorder abrupt exits.
-/

namespace CoreJS

variable {W : World}

namespace LinkedBehavior

def inRegion (region : Nat) (env : Env) (name : Name) : Bool :=
  (env.vars.lookup name).all fun a => a.region == region

theorem inRegion_owns {region env name} (h : inRegion region env name = true) {c : Addr}
    (found : env.vars.lookup name = some c) : c.region = region := by
  simpa [inRegion, found] using h

end LinkedBehavior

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

end local_

/-! ## Two units commute -/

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

theorem Sees.refl {r : Nat} {R : Addr → Prop} {s : State W} (h : s.region = r) : Sees r R s s :=
  ⟨h, h, rfl, rfl, fun _ _ => rfl⟩

/-- A successful local action under `inRegion` replaces only the unit's two rows
and returns to region zero. -/
theorem Local.inRegion_put {α : Type} {id : Nat} {m : M W α} {s t : State W} {v : α}
    (localStep : Local (id + 1) R m) (ok : inRegion id m s = .ok v t) :
    ∃ H C, t = { s.put (id + 1) H C with region := 0 } := by
  obtain ⟨u, ran, rfl⟩ := inRegion_ok_state ok
  obtain ⟨H, C, rfl, _⟩ := localStep _ _ _ _ (Sees.refl rfl) ran
  exact ⟨H, C, rfl⟩

end CoreJS

end
