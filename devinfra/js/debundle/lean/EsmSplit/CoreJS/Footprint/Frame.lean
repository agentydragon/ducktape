module

public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.Runtime.ClassOps

@[expose] public section

/-! State preservation for allocation, reads and writes to fresh objects and cells. -/

namespace CoreJS

variable {W : World}

/-- `s'` has everything `s` has, unchanged: the objects, the bindings, the output. It may have more objects and bindings. -/
structure Extends (s s' : State W) : Prop where
  objs : ∀ a o, s.objAt a = some o → s'.objAt a = some o
  cells : ∀ a b, s.cellAt a = some b → s'.cellAt a = some b
  out : s'.out = s.out
  region : s'.region = s.region
  world : s'.world = s.world

theorem Extends.refl (s : State W) : Extends s s :=
  ⟨fun _ _ h => h, fun _ _ h => h, rfl, rfl, rfl⟩

theorem Extends.trans {s t u : State W} (h : Extends s t) (h' : Extends t u) : Extends s u :=
  ⟨fun a o ha => h'.objs a o (h.objs a o ha), fun a b ha => h'.cells a b (h.cells a b ha),
    h'.out.trans h.out, h'.region.trans h.region, h'.world.trans h.world⟩

/-- An address that is free in `s` was free in everything `s` extends. -/
theorem Extends.fresh {base s : State W} (h : Extends base s) {a : Addr} (ha : s.objAt a = none) :
    base.objAt a = none := by
  cases hb : base.objAt a with
  | none => rfl
  | some o =>
    rw [h.objs a o hb] at ha; cases ha

theorem Extends.freshCell {base s : State W} (h : Extends base s) {a : Addr}
    (ha : s.cellAt a = none) : base.cellAt a = none := by
  cases hb : base.cellAt a with
  | none => rfl
  | some o =>
    rw [h.cells a o hb] at ha; cases ha

/-- However the computation ended, its state extends `base`. -/
def Res.Keeps {α : Type} (base : State W) : Res W α → Prop
  | .ok _ s | .throw _ s | .unknown _ s => Extends base s
  | .fuel => True
  | .violated _ => True

theorem keeps_bind {α β : Type} {m : M W α} {f : α → M W β} {base s : State W}
    (hm : (m s).Keeps base) (hf : ∀ a s', m s = .ok a s' → Extends base s' → (f a s').Keeps base) :
    ((m >>= f) s).Keeps base := by
  rw [M.bind_apply]
  cases h : m s with
  | ok a s' =>
    rw [h] at hm; exact hf a s' h hm
  | throw v s' =>
    rw [h] at hm; exact hm
  | unknown why s' =>
    rw [h] at hm; exact hm
  | fuel => trivial
  | violated _ => trivial

/-- A computation that reads the state and leaves it as it is. -/
def Inert {α : Type} (m : M W α) : Prop :=
  ∀ s,
    match m s with
    | .ok _ s' | .throw _ s' | .unknown _ s' => s' = s
    | .fuel => True
    | .violated _ => True

theorem Inert.keeps {α : Type} {m : M W α} (h : Inert m) {base s : State W} (hb : Extends base s) :
    (m s).Keeps base := by
  have := h s
  cases hm : m s <;> simp_all [Res.Keeps]

theorem Inert.ok {α : Type} {m : M W α} (h : Inert m) {s s' : State W} {a : α}
    (hm : m s = .ok a s') : s' = s := by
  have := h s
  rw [hm] at this
  exact this

theorem inert_pure {α : Type} (a : α) : Inert (pure a : M W α) := fun _ => rfl

theorem inert_getState : Inert (getState : M W (State W)) := fun _ => rfl

theorem inert_throwErr {α : Type} (k : ErrorKind) (msg : String) : Inert (throwErr k msg : M W α) :=
  fun _ => rfl

theorem inert_unknown {α : Type} (why : String) : Inert (unknown why : M W α) := fun _ => rfl

theorem inert_lift {α : Type} (x : Except Abort α) : Inert (lift x : M W α) := by
  intro s
  rcases x with (_ | _) | _ <;> rfl

theorem inert_bind {α β : Type} {m : M W α} {f : α → M W β} (hm : Inert m) (hf : ∀ a, Inert (f a)) :
    Inert (m >>= f) := by
  intro s
  show
    match
      (match m s with
        | .ok a s' => f a s'
        | .throw v s' => .throw v s'
        | .unknown why s' => .unknown why s'
        | .fuel => .fuel
        | .violated promise => .violated promise :
        Res W β) with
    | .ok _ s' | .throw _ s' | .unknown _ s' => s' = s
    | .fuel => True
    | .violated _ => True
  have h := hm s
  cases hms : m s with
  | ok a s' =>
    rw [hms] at h
    subst h
    exact hf a s'
  | throw v s' =>
    rw [hms] at h; exact h
  | unknown why s' =>
    rw [hms] at h; exact h
  | fuel => trivial
  | violated _ => trivial

theorem inert_getNonProxyObj (a : Addr) : Inert (getNonProxyObj a : M W Obj) := by
  intro s
  unfold getNonProxyObj
  cases s.objAt a with
  | none => rfl
  | some o => cases h : o.proxy <;> simp [h, unknown]

theorem inert_lookupProp (a : Addr) (key : PropertyKey) : Inert (lookupProp a key : M W (Option Property)) := by
  intro s
  unfold lookupProp
  cases proxyLookup s a key <;> cases hostConstructorLookup s a key <;>
    cases findProp s s.objectCount a key <;> rfl

/-- Even in a configured realm a successful read is inert. -/
theorem readVar_success_state {env : Env} {x : Name} {s t : State W} {v : Val}
    (h : readVar env x s = .ok v t) : t = s := by
  cases addr : env.vars.lookup x with
  | none => simp [readVar, addr, throwErr, throwVal] at h
  | some a =>
    cases cell : s.cellAt a with
    | none =>
      cases realm : W.errorRealm <;>
        simp [readVar, addr, M.bind_apply, getState, cell, realm, unknown, throwErr, throwVal] at h
    | some b =>
      obtain ⟨value, mutable⟩ := b
      cases value <;> simp [readVar, addr, M.bind_apply, getState, cell, pure] at h
      exact h.2.symm

/-! ## The steps that change the state -/

private def rowAt (rows : Array (Array α)) (a : Addr) : Option α :=
  (rows[a.region]?).bind (·[a.index]?)

private theorem rowAt_push {rows : Array (Array α)} {r : Nat} {row : Array α}
    (h : rows[r]? = some row) (x : α) (a : Addr) :
    rowAt (rows.set! r (row.push x)) a = if a = ⟨r, row.size⟩ then some x else rowAt rows a := by
  have hlt : r < rows.size := by
    rcases Nat.lt_or_ge r rows.size with lt | ge
    · exact lt
    · rw [Array.getElem?_eq_none ge] at h; cases h
  rcases a with ⟨q, i⟩
  by_cases hr : q = r
  · subst q
    have heq : rows[r] = row := by simpa [Array.getElem?_eq_getElem hlt] using h
    by_cases hi : i = row.size
    · subst i; simp [rowAt, hlt]
    · simp [rowAt, hlt, hi, Array.getElem?_push, heq]
  · have hne : ¬r = q := fun eq => hr eq.symm
    simp [rowAt, hr, hne]

private theorem rowAt_modify (rows : Array (Array α)) (a : Addr) (f : α → α) (a' : Addr)
    (h : a' ≠ a) : rowAt (rows.modify a.region (·.modify a.index f)) a' = rowAt rows a' := by
  rcases a with ⟨r, i⟩
  rcases a' with ⟨r', i'⟩
  by_cases hr : r = r'
  · subst hr
    have hi : ¬i = i' := fun h' => h (by rw [h'])
    simp only [rowAt, Array.getElem?_modify, ite_true]
    cases rows[r]? <;> simp [Array.getElem?_modify, hi]
  · simp [rowAt, Array.getElem?_modify, hr]

theorem objAt_push {s : State W} {objs : Array Obj} (h : s.heap[s.region]? = some objs) (o : Obj)
    (a : Addr) :
    ({ s with heap := s.heap.set! s.region (objs.push o) } : State W).objAt a =
      if a = ⟨s.region, objs.size⟩ then some o else s.objAt a :=
  rowAt_push h o a

theorem cellAt_push {s : State W} {bs : Array Binding} (h : s.cells[s.region]? = some bs)
    (b : Binding) (a : Addr) :
    ({ s with cells := s.cells.set! s.region (bs.push b) } : State W).cellAt a =
      if a = ⟨s.region, bs.size⟩ then some b else s.cellAt a :=
  rowAt_push h b a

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

theorem objAt_modify (s : State W) (a : Addr) (f : Obj → Obj) (a' : Addr) (h : a' ≠ a) :
    ({ s with heap := s.heap.modify a.region (·.modify a.index f) } : State W).objAt a' =
      s.objAt a' :=
  rowAt_modify s.heap a f a' h

theorem cellAt_modify (s : State W) (a : Addr) (f : Binding → Binding) (a' : Addr) (h : a' ≠ a) :
    ({ s with cells := s.cells.modify a.region (·.modify a.index f) } : State W).cellAt a' =
      s.cellAt a' :=
  rowAt_modify s.cells a f a' h

/-- `alloc` gives an address that was free, and extends the state. -/
theorem alloc_ok {o : Obj} {s s' : State W} {a : Addr} (h : alloc o s = .ok a s') :
    s.objAt a = none ∧ Extends s s' := by
  unfold alloc at h
  split at h
  · rename_i objs hobjs
    cases h
    refine ⟨by simp [State.objAt, hobjs], fun a' o' ha' => ?_, fun _ _ hc => hc, rfl, rfl, rfl⟩
    rw [objAt_push hobjs]
    split
    · rename_i heq
      subst heq
      simp [State.objAt, hobjs] at ha'
    · exact ha'
  · cases h

theorem alloc_keeps (o : Obj) {base s : State W} (hb : Extends base s) :
    (alloc o s).Keeps base := by
  cases h : alloc o s with
  | ok a s' => exact hb.trans (alloc_ok h).2
  | throw v s' =>
    unfold alloc at h; split at h <;> cases h
  | unknown why s' =>
    unfold alloc at h; split at h <;> cases h; exact hb
  | fuel => trivial
  | violated _ => trivial

theorem readVar_keeps (env : Env) (x : Name) {base s : State W} (hb : Extends base s) :
    (readVar env x s).Keeps base := by
  cases addr : env.vars.lookup x with
  | none => simp only [readVar, addr]; exact hb
  | some a =>
    simp only [readVar, addr, M.bind_apply, getState]
    cases cell : s.cellAt a with
    | none => cases W.errorRealm <;> exact hb
    | some b =>
      obtain ⟨value, mutable⟩ := b
      cases value with
      | some => exact hb
      | none =>
        simp only [Error.raiseNative]
        cases Error.prototype? W.errorRealm (some .reference)
        · exact hb
        · exact keeps_bind (alloc_keeps _ hb) fun _ _ _ h => h

theorem newCell_ok {b : Binding} {s s' : State W} {a : Addr} (h : newCell b s = .ok a s') :
    s.cellAt a = none ∧ Extends s s' := by
  unfold newCell at h
  split at h
  · rename_i bs hbs
    cases h
    refine ⟨by simp [State.cellAt, hbs], fun _ _ ho => ho, fun a' b' ha' => ?_, rfl, rfl, rfl⟩
    rw [cellAt_push hbs]
    split
    · rename_i heq
      subst heq
      simp [State.cellAt, hbs] at ha'
    · exact ha'
  · cases h

/-- A change to an object that `base` does not have keeps `base`. -/
theorem modifyObj_keeps (a : Addr) (f : Obj → Obj) {base s : State W} (hb : Extends base s)
    (ha : base.objAt a = none) : (modifyObj a f s).Keeps base := by
  refine ⟨fun a' o h => ?_, hb.cells, hb.out, hb.region, hb.world⟩
  have hne : a' ≠ a := fun heq => by
    rw [heq, ha] at h; cases h
  show State.objAt _ a' = some o
  rw [objAt_modify s a f a' hne]
  exact hb.objs a' o h

theorem initializeObj_keeps (a : Addr) (f : Obj → Obj) {base s : State W} (hb : Extends base s)
    (ha : base.objAt a = none) : (initializeObj a f s).Keeps base := by
  unfold initializeObj
  split
  · exact modifyObj_keeps a f hb ha
  · exact hb

theorem writeObj_keeps (a : Addr) (f : Obj → Obj) {base s : State W} (hb : Extends base s)
    (ha : base.objAt a = none) : (writeObj a f s).Keeps base := by
  unfold writeObj
  split
  · trivial
  · exact modifyObj_keeps a (Obj.withWrite f) hb ha

theorem setCell_keeps (a : Addr) (v : Val) {base s : State W} (hb : Extends base s)
    (ha : base.cellAt a = none) : (setCell a v s).Keeps base := by
  refine ⟨hb.objs, fun a' b h => ?_, hb.out, hb.region, hb.world⟩
  have hne : a' ≠ a := fun heq => by
    rw [heq, ha] at h; cases h
  show State.cellAt _ a' = some b
  rw [cellAt_modify s a _ a' hne]
  exact hb.cells a' b h

theorem newCell_keeps (b : Binding) {base s : State W} (hb : Extends base s) :
    (newCell b s).Keeps base := by
  cases h : newCell b s with
  | ok a s' => exact hb.trans (newCell_ok h).2
  | throw v s' =>
    unfold newCell at h; split at h <;> cases h
  | unknown why s' =>
    unfold newCell at h; split at h <;> cases h; exact hb
  | fuel => trivial
  | violated _ => trivial

theorem newCells_keeps (bs : List (Name × Binding)) {base s : State W} (hb : Extends base s) :
    (newCells bs s).Keeps base := by
  induction bs generalizing s with
  | nil => exact (inert_pure _).keeps hb
  | cons b rest ih =>
    obtain ⟨x, b⟩ := b
    unfold newCells
    refine keeps_bind (newCell_keeps b hb) fun a s1 _ hb1 => ?_
    refine keeps_bind (ih hb1) fun frame s2 _ hb2 => ?_
    exact (inert_pure _).keeps hb2

theorem declare_keeps (env : Env) (bs : List (Name × Binding)) {base s : State W}
    (hb : Extends base s) : (declare env bs s).Keeps base := by
  unfold declare
  exact keeps_bind (newCells_keeps bs hb) fun frame s1 _ hb1 => (inert_pure _).keeps hb1

/-- One declared name is first in the new scope, at an address that was free. -/
theorem declare_one {env env' : Env} {x : Name} {b : Binding} {s s' : State W}
    (h : declare env [(x, b)] s = .ok env' s') :
    ∃ c, env'.vars.lookup x = some c ∧ s.cellAt c = none := by
  unfold declare at h
  obtain ⟨frame, t, hf, h⟩ := bind_ok h
  unfold newCells at hf
  obtain ⟨c, t1, hc, hf⟩ := bind_ok hf
  unfold newCells at hf
  cases hf
  cases h
  exact ⟨c, by simp, (newCell_ok hc).1⟩

theorem initVar_keeps {env : Env} {x : Name} {c : Addr} (v : Val) {base s : State W}
    (hb : Extends base s) (hx : env.vars.lookup x = some c) (hc : base.cellAt c = none) :
    (initVar env x v s).Keeps base := by
  unfold initVar
  rw [hx]
  exact setCell_keeps c v hb hc

theorem selfScope_keeps (env : Env) (self : Bool) (x : Name) {base s : State W}
    (hb : Extends base s) : (selfScope env self x s).Keeps base := by
  unfold selfScope
  split
  · exact declare_keeps _ _ hb
  · exact (inert_pure _).keeps hb

/-- Giving a function or a class its own name writes a binding that `selfScope` made, so one `base` does not have. -/
theorem initSelf_keeps {env env1 : Env} {self : Bool} {x : Name} (v : Val) {base s0 s1 s : State W}
    (h : selfScope env self x s0 = .ok env1 s1) (h0 : Extends base s0) (hb : Extends base s) :
    (initSelf env1 self x v s).Keeps base := by
  unfold initSelf
  split
  · rename_i hs
    unfold selfScope at h
    simp only [hs, ite_true] at h
    obtain ⟨c, hc, hfree⟩ := declare_one h
    exact initVar_keeps v hb hc (h0.freshCell hfree)
  · exact (inert_pure _).keeps hb

theorem addPrototype_keeps (a : Addr) (kind : FuncKind) {base s : State W} (hb : Extends base s)
    (ha : base.objAt a = none) : (addPrototype a kind s).Keeps base := by
  unfold addPrototype
  exact keeps_bind (alloc_keeps _ hb) fun p s' _ hb' => initializeObj_keeps a _ hb' ha

theorem makeFunc_keeps (env : Env) (f : Func) {base s : State W} (hb : Extends base s)
    (displayName : DisplayName := f.display) : (makeFunc env f displayName s).Keeps base := by
  unfold makeFunc
  refine keeps_bind (selfScope_keeps _ _ _ hb) fun env1 s1 h1 hb1 => ?_
  refine keeps_bind (alloc_keeps _ hb1) fun a s2 h2 hb2 => ?_
  have ha : base.objAt a = none := hb1.fresh (alloc_ok h2).1
  refine keeps_bind ?_ fun _ s3 _ hb3 => ?_
  · split
    · exact addPrototype_keeps a _ hb2 ha
    · exact (inert_pure _).keeps hb2
  · exact keeps_bind (initSelf_keeps _ h1 hb hb3) fun _ s4 _ hb4 => (inert_pure _).keeps hb4

theorem makeClassMethod_keeps (env : Env) (home : Addr) (key : PropertyKey) (affix : String)
    (f : Func) {base s : State W} (hb : Extends base s) :
    (makeClassMethod env home key affix f s).Keeps base := by
  cases key with
  | str => exact makeFunc_keeps _ f hb _
  | symbol id =>
    cases id with
    | wellKnown => exact makeFunc_keeps _ f hb _
    | registered | fresh => exact (inert_unknown _).keeps hb

/-- A property defined on an object that `base` does not have. -/
theorem defineOwn_keeps (a : Addr) (k : PropertyKey) (d : Desc) {base s : State W}
    (hb : Extends base s) (ha : base.objAt a = none) : (defineOwn a k d s).Keeps base := by
  unfold defineOwn defineOwnWith
  refine keeps_bind ((inert_getNonProxyObj a).keeps hb) fun o s1 _ hb1 => ?_
  split
  · exact (inert_throwErr _ _).keeps hb1
  split
  · exact (inert_unknown _).keeps hb1
  split
  · exact (inert_unknown _).keeps hb1
  · refine keeps_bind ((inert_lift _).keeps hb1) fun r s2 _ hb2 => ?_
    split
    · exact writeObj_keeps a _ hb2 ha
    · exact (inert_throwErr _ _).keeps hb2

/-- Defining a data property on a receiver allocated since the checkpoint
preserves every object and cell that already existed there. -/
theorem Extends.afterCreateData {base s t : State W} (before : Extends base s)
    (fresh : base.objAt a = none) (wrote : createData a k v s = .ok () t) : Extends base t := by
  have frame : (createData a k v s).Keeps base := defineOwn_keeps a k _ before fresh
  rwa [wrote] at frame

theorem staticInitializers_plain {members : List ClassMember} (h : plainClassMembers members = true)
    (keys : List (Bool × PropertyKey)) : staticInitializers members keys = [] := by
  induction members with
  | nil => rfl
  | cons m ms ih =>
    cases m <;> try simp only [plainClassMembers, Bool.false_eq_true] at h
    all_goals
      rename_i static k f
      cases k <;> simp only [plainClassMembers, Bool.false_eq_true] at h
      exact ih h

theorem staticInitializers_allocOnly {members : List ClassMember}
    (h : allocOnlyClassMembers members = true) (keys : List (Bool × PropertyKey))
    {step : Option PropertyKey × Expr} (hs : step ∈ staticInitializers members keys) :
    step.2.allocOnly = true ∧ ∀ x, x ∈ step.2.readsNow → x ∈ readsNowClassMembers members := by
  induction members generalizing keys with
  | nil => simp [staticInitializers] at hs
  | cons m ms ih =>
    cases m with
    | field static k
      init =>
      cases static <;> cases k <;>
        simp only [allocOnlyClassMembers, Bool.false_eq_true, Bool.and_eq_true] at h
      all_goals cases keys <;> simp_all [staticInitializers, readsNowClassMembers]
      all_goals
        first
        | exact ih _ hs
        | exact ⟨(ih _ hs).1, fun x hx => Or.inr ((ih _ hs).2 x hx)⟩
        | rcases hs with rfl | hs
          · exact ⟨h.1, fun _ hx => Or.inl hx⟩
          · exact ⟨(ih _ hs).1, fun x hx => Or.inr ((ih _ hs).2 x hx)⟩
    | method static k f
    | getter static k f
    | setter static k
      f =>
      cases k <;> simp only [allocOnlyClassMembers, Bool.false_eq_true] at h
      simpa [staticInitializers, readsNowClassMembers] using ih h keys hs
    | staticBlock _ => simp [allocOnlyClassMembers] at h

/-- As `Extends`, but the binding at `c` may have a new value. -/
structure ExtendsBut (c : Option Addr) (s s' : State W) : Prop where
  objs : ∀ a o, s.objAt a = some o → s'.objAt a = some o
  cells : ∀ a b, some a ≠ c → s.cellAt a = some b → s'.cellAt a = some b
  out : s'.out = s.out
  region : s'.region = s.region
  world : s'.world = s.world

theorem Extends.but {s s' : State W} (h : Extends s s') (c : Option Addr) : ExtendsBut c s s' :=
  ⟨h.objs, fun a b _ => h.cells a b, h.out, h.region, h.world⟩

def Res.KeepsBut {α : Type} (c : Option Addr) (base : State W) : Res W α → Prop
  | .ok _ s | .throw _ s | .unknown _ s => ExtendsBut c base s
  | .fuel => True
  | .violated _ => True

theorem Inert.keepsBut {α : Type} {m : M W α} (h : Inert m) (c : Option Addr) {base s : State W}
    (hb : Extends base s) : (m s).KeepsBut c base := by
  have := h.keeps hb
  cases hm : m s <;> rw [hm] at this <;>
    first
    | exact Extends.but this c
    | trivial

/-- A step that keeps all but `c`, then steps that change nothing. -/
theorem keepsBut_bind_inert {α β : Type} {m : M W α} {f : α → M W β} {c : Option Addr}
    {base s : State W} (hm : (m s).KeepsBut c base) (hf : ∀ a, Inert (f a)) :
    ((m >>= f) s).KeepsBut c base := by
  rw [M.bind_apply]
  cases h : m s with
  | ok a s' =>
    rw [h] at hm
    have hi := hf a s'
    show (f a s').KeepsBut c base
    cases hfa : f a s' <;> rw [hfa] at hi <;>
      first
      | (subst hi; exact hm)
      | trivial
  | throw v s' =>
    rw [h] at hm; exact hm
  | unknown why s' =>
    rw [h] at hm; exact hm
  | fuel => trivial
  | violated _ => trivial

/-- Steps that keep everything, then one that keeps all but `c`. -/
theorem keeps_bind_but {α β : Type} {m : M W α} {f : α → M W β} {c : Option Addr} {base s : State W}
    (hm : (m s).Keeps base) (hf : ∀ a s', Extends base s' → (f a s').KeepsBut c base) :
    ((m >>= f) s).KeepsBut c base := by
  rw [M.bind_apply]
  cases h : m s with
  | ok a s' =>
    rw [h] at hm; exact hf a s' hm
  | throw v s' =>
    rw [h] at hm; exact hm.but c
  | unknown why s' =>
    rw [h] at hm; exact hm.but c
  | fuel => trivial
  | violated _ => trivial

theorem setCell_keepsBut (c : Addr) (v : Val) {base s : State W} (hb : Extends base s) :
    (setCell c v s).KeepsBut (some c) base := by
  refine ⟨hb.objs, fun a b hne h => ?_, hb.out, hb.region, hb.world⟩
  have hne' : a ≠ c := fun heq => hne (by rw [heq])
  show State.cellAt _ a = some b
  rw [cellAt_modify s c _ a hne']
  exact hb.cells a b h

theorem initVar_keepsBut (env : Env) (x : Name) (v : Val) {base s : State W} (hb : Extends base s) :
    (initVar env x v s).KeepsBut (env.vars.lookup x) base := by
  unfold initVar
  cases env.vars.lookup x with
  | none => exact (inert_unknown _).keepsBut none hb
  | some c => exact setCell_keepsBut c v hb

theorem writeVar_keepsBut (env : Env) (x : Name) (v : Val) {base s : State W}
    (hb : Extends base s) : (writeVar env x v s).KeepsBut (env.vars.lookup x) base := by
  unfold writeVar
  cases env.vars.lookup x with
  | none => exact (inert_throwErr _ _).keepsBut none hb
  | some
    c =>
    show
      (match s.cellAt c with
            | some { value := some _, mutable := true } => setCell c v
            | some { value := some _, mutable := false } =>
              throwErr .type "assignment to constant variable"
            | _ => throwErr .reference s!"cannot access '{x}' before initialization" :
            M W Unit)
          s |>.KeepsBut
        (some c) base
    generalize s.cellAt c = cell
    rcases cell with _ | ⟨_ | _, _ | _⟩
    · exact (inert_throwErr _ _).keepsBut _ hb
    · exact (inert_throwErr _ _).keepsBut _ hb
    · exact (inert_throwErr _ _).keepsBut _ hb
    · exact (inert_throwErr _ _).keepsBut _ hb
    · exact setCell_keepsBut c v hb

end CoreJS

end
