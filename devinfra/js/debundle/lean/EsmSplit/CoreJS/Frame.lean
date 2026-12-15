module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.Fragment

@[expose] public section

/-!
# CoreJS: an expression that only allocates changes nothing that existed

The first footprint rule proved against the model. `Expr.allocOnly` ([`Fragment.lean`](Fragment.lean)) is the shape:
literals, names, functions, object literals with named data properties, array literals, and fixed-key classes with allocation-only static fields. `allocOnly_extends`: however such an expression ends, every
object and every binding that existed before is unchanged, and nothing is printed. What it made is new.
-/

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

/-- What a sequence ended well with, step by step. -/
theorem bind_ok {α β : Type} {m : M W α} {f : α → M W β} {s s' : State W} {b : β}
    (h : (m >>= f) s = .ok b s') : ∃ a t, m s = .ok a t ∧ f a t = .ok b s' := by
  have h' :
    (match m s with
        | .ok a s' => f a s'
        | .throw v s' => .throw v s'
        | .unknown why s' => .unknown why s'
        | .fuel => .fuel
        | .violated promise => .violated promise :
        Res W β) =
      .ok b s' :=
    h
  cases hm : m s with
  | ok a t =>
    rw [hm] at h'; exact ⟨a, t, rfl, h'⟩
  | throw v t =>
    rw [hm] at h'; cases h'
  | unknown why t =>
    rw [hm] at h'; cases h'
  | fuel =>
    rw [hm] at h'; cases h'
  | violated _ =>
    rw [hm] at h'; cases h'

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

theorem alloc_region {o : Obj} {s s' : State W} {a : Addr} (h : alloc o s = .ok a s') :
    a.region = s.region := by
  unfold alloc at h
  split at h
  · cases h; rfl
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

/-- Literal class keys cannot observe the surrounding state. -/
theorem evalExpr_str_inert (n : Nat) (env : Env) (key : JSString) :
    Inert (evalExpr n env (.str key) : M W Val) := by
  cases n <;> intro s
  · trivial
  · rfl

theorem evalMembers_plain_keeps (n : Nat) (env : Env) (proto c : Addr) (ms : List ClassMember)
    (h : plainClassMembers ms = true) {base s : State W} (hb : Extends base s)
    (hp : base.objAt proto = none) (hc : base.objAt c = none) :
    (evalMembers n env proto c ms s).Keeps base := by
  induction n generalizing ms s with
  | zero =>
    unfold evalMembers; trivial
  | succ n ih =>
    cases ms with
    | nil => exact (inert_pure _).keeps hb
    | cons m ms =>
      cases m <;> try simp only [plainClassMembers, Bool.false_eq_true] at h
      all_goals
        rename_i static k f
        cases k <;> simp only [plainClassMembers, Bool.false_eq_true] at h
      all_goals
        unfold evalMembers
        refine keeps_bind ((evalExpr_str_inert n env _).keeps hb) fun key s1 _ hb1 => ?_
        refine keeps_bind ((inert_lift _).keeps hb1) fun name s2 _ hb2 => ?_
        refine keeps_bind (makeClassMethod_keeps env _ name _ f hb2) fun value s3 _ hb3 => ?_
        refine keeps_bind (defineOwn_keeps _ name _ hb3 ?_) fun _ s4 _ hb4 => ?_
        · cases static <;> assumption
        · refine keeps_bind ((inert_pure _).keeps hb4) fun field s5 _ hb5 => ?_
          exact keeps_bind (ih ms h hb5) fun _ s6 _ hb6 => (inert_pure _).keeps hb6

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

theorem evalMembers_literal_keeps (n : Nat) (env : Env) (proto c : Addr) (ms : List ClassMember)
    (h : literalClassMembers ms = true) {base s : State W} (hb : Extends base s)
    (hp : base.objAt proto = none) (hc : base.objAt c = none) :
    (evalMembers n env proto c ms s).Keeps base := by
  induction n generalizing ms s with
  | zero =>
    unfold evalMembers; trivial
  | succ n ih =>
    cases ms with
    | nil => exact (inert_pure _).keeps hb
    | cons m ms =>
      cases m with
      | field static k
        init =>
        cases k <;> simp only [literalClassMembers, Bool.false_eq_true] at h
        unfold evalMembers
        refine keeps_bind ((evalExpr_str_inert n env _).keeps hb) fun _ s1 _ hb1 => ?_
        refine keeps_bind ((inert_lift _).keeps hb1) fun _ s2 _ hb2 => ?_
        refine keeps_bind ((inert_pure _).keeps hb2) fun _ s3 _ hb3 => ?_
        exact keeps_bind (ih ms h hb3) fun _ s4 _ hb4 => (inert_pure _).keeps hb4
      | method static k f
      | getter static k f
      | setter static k
        f =>
        cases k <;> simp only [literalClassMembers, Bool.false_eq_true] at h
        unfold evalMembers
        refine keeps_bind ((evalExpr_str_inert n env _).keeps hb) fun _ s1 _ hb1 => ?_
        refine keeps_bind ((inert_lift _).keeps hb1) fun name s2 _ hb2 => ?_
        refine keeps_bind (makeClassMethod_keeps env _ name _ f hb2) fun _ s3 _ hb3 => ?_
        refine keeps_bind (defineOwn_keeps _ name _ hb3 ?_) fun _ s4 _ hb4 => ?_
        · cases static <;> assumption
        · refine keeps_bind ((inert_pure _).keeps hb4) fun _ s5 _ hb5 => ?_
          exact keeps_bind (ih ms h hb5) fun _ s6 _ hb6 => (inert_pure _).keeps hb6
      | staticBlock _ => simp [literalClassMembers] at h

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

theorem evalStaticInitializers_keeps (n : Nat) (env : Env) (target : Addr)
    (ih :
      ∀ env e (base s : State W),
        e.allocOnly = true → Extends base s → (evalExpr n env e s).Keeps base)
    (plan : List (Option PropertyKey × Expr)) (h : ∀ step ∈ plan, step.2.allocOnly = true)
    {base s : State W} (hb : Extends base s) (ha : base.objAt target = none) :
    (evalStaticInitializers (evalExpr n env) target plan s).Keeps base := by
  induction plan generalizing s with
  | nil => exact (inert_pure _).keeps hb
  | cons step rest ihPlan =>
    obtain ⟨key, init⟩ := step
    unfold evalStaticInitializers
    refine keeps_bind (ih env init base s (h (key, init) (by simp)) hb) fun value s1 _ hb1 => ?_
    refine keeps_bind ?_ fun _ s2 _ hb2 => ihPlan (fun step hs => h step (by simp [hs])) hb2
    cases key with
    | none => exact (inert_pure _).keeps hb1
    | some key => exact defineOwn_keeps target key _ hb1 ha

/-- With fixed prototype parents, an anonymous class with plain members preserves the existing state. -/
theorem finishDerived_plain_keeps (n : Nat) (env : Env) (name : DisplayName) (members : List ClassMember)
    (parents : Addr × Option Addr) (h : plainClassMembers members = true) {base s : State W}
    (hb : Extends base s) :
    ((finishDerived (evalMembers n) env name false members parents none) s).Keeps base := by
  unfold finishDerived
  simp only [plainClassMembers_fieldInits h, List.zip_nil_right, List.filterMap_nil,
    List.isEmpty_nil]
  refine keeps_bind (alloc_keeps _ hb) fun proto s1 h1 hb1 => ?_
  have hp : base.objAt proto = none := hb.fresh (alloc_ok h1).1
  refine keeps_bind (alloc_keeps _ hb1) fun c s2 h2 hb2 => ?_
  have hc : base.objAt c = none := hb1.fresh (alloc_ok h2).1
  refine keeps_bind (initializeObj_keeps proto _ hb2 hp) fun _ s3 _ hb3 => ?_
  refine keeps_bind (evalMembers_plain_keeps n env proto c members h hb3 hp hc) fun _ s4 _ hb4 => ?_
  exact keeps_bind ((inert_pure ()).keeps hb4) fun _ s5 _ hb5 => (inert_pure _).keeps hb5

/-! ## The shape, and the theorem -/

/-- Both admitted unary operations return a value determined by the operand alone. -/
theorem evalExpr_localUnary {W : World} {op : UnOp} {operand : Expr}
    (h : localUnaryOperand op operand = true) (n : Nat) (env : Env) :
    evalExpr (W := W) (n + 1) env (.unary op operand) =
      (evalExpr n env operand >>= fun v => lift (unop (initialState W 0 []) op v)) := by
  rcases localUnaryOperand_ops h with h | h | h <;> cases h <;> rfl

/-- At any fuel, a literal arithmetic tree either runs out of fuel or returns
a Number independent of the state. Use the evaluator's own binary operation,
so the move proof does not fold constants or approximate IEEE arithmetic. -/
theorem evalExpr_literalArithmetic (fuel : Nat) (env : Env) (e : Expr)
    (h : e.literalArithmetic = true) :
    (evalExpr fuel env e : M W Val) = outOfFuel ∨
      ∃ x : Float, evalExpr (W := W) fuel env e = pure (.num x) := by
  induction fuel generalizing e with
  | zero => exact Or.inl rfl
  | succ n
    ih =>
    cases e <;> simp only [Expr.literalArithmetic, Bool.false_eq_true, Bool.and_eq_true] at h
    case num x => exact Or.inr ⟨x, rfl⟩
    case binary op a b =>
      obtain ⟨⟨hop, ha⟩, hb⟩ := h
      rw [evalExpr]
      rcases ih a ha with hf | ⟨x, hx⟩
      · rw [hf]; exact Or.inl rfl
      rw [hx]
      rcases ih b hb with hf | ⟨y, hy⟩
      · rw [hf]; exact Or.inl rfl
      rw [hy]
      cases op <;>
        first
        | contradiction
        | exact Or.inr ⟨_, rfl⟩

/-- A padded literal runs out of fuel below its depth and otherwise returns
the literal value without reading or changing state. -/
theorem evalExpr_padded (fuel : Nat) (env : Env) (e : Expr) (h : e.padded = true) :
    fuel < e.paddingDepth ∧ (evalExpr fuel env e : M W Val) = outOfFuel ∨
      ∃ v, evalExpr (W := W) fuel env e = pure v := by
  induction fuel generalizing e with
  | zero =>
    obtain ⟨b, rfl, _⟩ := Expr.padded_iff h
    exact Or.inl ⟨Nat.zero_lt_succ _, rfl⟩
  | succ n ih =>
    obtain ⟨b, rfl, hb⟩ := Expr.padded_iff h
    cases n with
    | zero =>
      have pos : 0 < b.paddingDepth := by
        unfold Expr.paddingDepth
        split <;> omega
      exact Or.inl ⟨Nat.succ_lt_succ pos, rfl⟩
    | succ n =>
      rcases hb with lit | padded
      · cases b <;> simp only [Expr.isLiteral, Bool.false_eq_true] at lit <;> exact Or.inr ⟨_, rfl⟩
      · have evalPad : (evalExpr (n + 2) env (.seq .undef b) : M W Val) =
            evalExpr (n + 1) env b := rfl
        rw [evalPad]
        rcases ih b padded with ⟨small, run⟩ | done
        · exact Or.inl ⟨Nat.succ_lt_succ small, run⟩
        · exact Or.inr done

theorem allocOnly_keeps (n : Nat) :
    (∀ env e (base s : State W),
        e.allocOnly = true → Extends base s → (evalExpr n env e s).Keeps base) ∧
      (∀ env es (base s : State W),
        allocOnlyAll es = true → Extends base s → (evalArgs n env es s).Keeps base) ∧
      (∀ env a ps (base s : State W),
        allocOnlyProps ps = true →
          Extends base s → base.objAt a = none → (evalProps n env a ps s).Keeps base) := by
  induction n with
  | zero =>
    refine
      ⟨fun env e base s _ _ => ?_, fun env es base s _ _ => ?_, fun env a ps base s _ _ _ => ?_⟩
    · unfold evalExpr; trivial
    · unfold evalArgs; trivial
    · unfold evalProps; trivial
  | succ n ih =>
    obtain ⟨ihE, ihA, ihP⟩ := ih
    refine
      ⟨fun env e base s he hb => ?_, fun env es base s he hb => ?_, fun env a ps base s he hb ha =>
        ?_⟩
    · cases e <;> try simp only [Expr.allocOnly, Bool.false_eq_true] at he
      all_goals try unfold evalExpr
      case undef | null | bool | num | str | host | this => exact (inert_pure _).keeps hb
      case regexp data =>
        exact
          keeps_bind (alloc_keeps (regexpObject data) hb) fun a _ _ h =>
            (inert_pure (Val.obj a)).keeps h
      case binary op a b =>
        change (evalExpr (n + 1) env (.binary op a b) s).Keeps base
        rcases evalExpr_literalArithmetic (W := W) (n + 1) env _ he with hf | ⟨x, hx⟩
        · rw [hf]; trivial
        · rw [hx]; exact (inert_pure _).keeps hb
      case seq a b =>
        change (evalExpr (n + 1) env (.seq a b) s).Keeps base
        rcases evalExpr_padded (W := W) (n + 1) env _ he with ⟨_, hf⟩ | ⟨_, hv⟩
        · rw [hf]; trivial
        · rw [hv]; exact (inert_pure _).keeps hb
      case var x => exact readVar_keeps env x hb
      case unary op operand =>
        simp only [Bool.and_eq_true] at he
        obtain ⟨hop, ha⟩ := he
        change (evalExpr (n + 1) env (.unary op operand) s).Keeps base
        rw [evalExpr_localUnary hop]
        exact keeps_bind (ihE env operand base s ha hb) fun _ _ _ h => (inert_lift _).keeps h
      case func f => exact makeFunc_keeps env f hb
      case obj props =>
        refine keeps_bind (alloc_keeps _ hb) fun a s1 h1 hb1 => ?_
        refine
          keeps_bind (ihP env a props base s1 he hb1 (hb.fresh (alloc_ok h1).1)) fun _ s2 _ hb2 =>
            ?_
        exact (inert_pure _).keeps hb2
      case cls name self ctor
        members =>
        refine keeps_bind (selfScope_keeps env self name.spelling hb) fun env1 s1 h1 hb1 => ?_
        refine keeps_bind (alloc_keeps _ hb1) fun proto s2 h2 hb2 => ?_
        have hp : base.objAt proto = none := hb1.fresh (alloc_ok h2).1
        refine keeps_bind (alloc_keeps _ hb2) fun c s3 h3 hb3 => ?_
        have hc : base.objAt c = none := hb2.fresh (alloc_ok h3).1
        refine keeps_bind (initializeObj_keeps proto _ hb3 hp) fun _ s4 _ hb4 => ?_
        refine
          keeps_bind
            (evalMembers_literal_keeps n env1 proto c members (allocOnlyClassMembers_literal he) hb4
              hp hc)
            fun keys s5 _ hb5 => ?_
        refine keeps_bind (modifyObj_keeps c _ hb5 hc) fun _ s6 _ hb6 => ?_
        refine keeps_bind (initSelf_keeps _ h1 hb hb6) fun _ s7 _ hb7 => ?_
        refine
          keeps_bind
            (evalStaticInitializers_keeps n _ c ihE _
              (fun _ hs => (staticInitializers_allocOnly he keys hs).1) hb7 hc)
            fun _ s8 _ hb8 => ?_
        exact (inert_pure _).keeps hb8
      case arr elems =>
        refine keeps_bind (ihA env elems base s he hb) fun vs s1 _ hb1 => ?_
        refine keeps_bind (alloc_keeps _ hb1) fun a s2 _ hb2 => ?_
        exact (inert_pure _).keeps hb2
    · cases es with
      | nil =>
        unfold evalArgs; exact (inert_pure _).keeps hb
      | cons e es =>
        simp only [allocOnlyAll, Bool.and_eq_true] at he
        simp only [evalArgs, Expr.argument_of_allocOnly he.1, Bool.false_eq_true, ↓reduceIte]
        refine keeps_bind (ihE env e base s he.1 hb) fun v s1 _ hb1 => ?_
        change ((evalArgs n env es >>= fun rest => pure ([v] ++ rest)) s1).Keeps base
        refine keeps_bind (ihA env es base s1 he.2 hb1) fun vs s2 _ hb2 => ?_
        exact (inert_pure _).keeps hb2
    · cases ps with
      | nil =>
        unfold evalProps; exact (inert_pure _).keeps hb
      | cons p ps =>
        cases p with
        | init k
          v =>
          simp only [allocOnlyProps, Bool.and_eq_true] at he
          unfold evalProps
          refine keeps_bind (ihE env k base s (Expr.allocOnly_of_propertyKey he.1.1) hb)
            fun kv s1 _ hb1 => ?_
          refine keeps_bind ((inert_lift _).keeps hb1) fun name s2 _ hb2 => ?_
          refine keeps_bind (ihE env v base s2 he.1.2 hb2) fun vv s3 _ hb3 => ?_
          exact
            keeps_bind (defineOwn_keeps a name _ hb3 ha) fun _ s4 _ hb4 =>
              ihP env a ps base s4 he.2 hb4 ha
        | method k f =>
          cases k <;> simp only [allocOnlyProps, Bool.false_eq_true] at he
          rename_i key
          unfold evalProps
          refine keeps_bind (ihE env (.str key) base s rfl hb) fun _ s1 _ hb1 => ?_
          refine keeps_bind ((inert_lift _).keeps hb1) fun name s2 _ hb2 => ?_
          refine keeps_bind (makeClassMethod_keeps env a name "" f hb2) fun _ s3 _ hb3 => ?_
          exact
            keeps_bind (defineOwn_keeps a name _ hb3 ha) fun _ s4 _ hb4 =>
              ihP env a ps base s4 he hb4 ha
        | getter
        | setter
        | proto
        | spread => simp only [allocOnlyProps, Bool.false_eq_true] at he

/-- **An expression that only allocates changes nothing that existed**, however it ends: with a value, with a throw
(a name in its dead zone), or out of fuel. Every object and binding of `s` is in the final state unchanged, and the
output is the same. -/
theorem allocOnly_extends {e : Expr} (h : e.allocOnly = true) (fuel : Nat) (env : Env)
    (s : State W) : (evalExpr fuel env e s).Keeps s :=
  (allocOnly_keeps fuel).1 env e s s h (Extends.refl s)

/-! ## A declaration whose initializer only allocates binds its name and nothing else -/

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

/-- **A declaration whose initializer only allocates** leaves every object that existed as it was, prints nothing, and
changes no binding but the one of its name. This is the footprint "binds `x`, no effect" for such a unit. -/
theorem decl_allocOnly {e : Expr} (h : e.allocOnly = true) (fuel : Nat) (env : Env)
    (kind : DeclKind) (x : Name) (s : State W) :
    (execStmt fuel env (.decl kind x e) s).KeepsBut (env.vars.lookup x) s := by
  cases fuel with
  | zero =>
    unfold execStmt; trivial
  | succ n =>
    cases kind <;> unfold execStmt
    case var =>
      refine keeps_bind_but (allocOnly_extends h n env s) fun v s1 hb1 => ?_
      exact keepsBut_bind_inert (writeVar_keepsBut env x v hb1) fun _ => inert_pure _
    all_goals
      refine keeps_bind_but (allocOnly_extends h n env s) fun v s1 hb1 => ?_
      exact keepsBut_bind_inert (initVar_keepsBut env x v hb1) fun _ => inert_pure _

end CoreJS

end
