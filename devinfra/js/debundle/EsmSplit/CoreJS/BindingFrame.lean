module

public import EsmSplit.CoreJS.Request.Frame
import EsmSplit.CoreJS.KeyLookup

@[expose] public section

/-!
# Reachability frames for lexical scopes

A new cell belongs to the running unit's region. The caller supplies a
capability envelope that admits fresh cells there and contains any edges
in their initial values. The same envelope then contains the new scope
and any sub-environment a closure captures.
-/

namespace CoreJS

variable {W : World} {α : Type}

theorem reachFrame_newCell {r R cells A} (away : Away r R A)
    (outside : ∀ a, Runs G r a.region → A (.cell a)) (b : Binding) (safe : ∀ n ∈ b.nodes, A n) :
    ReachFrame G r R cells A (fun a => A (.cell a)) (newCell b : M W Addr) := by
  constructor
  · intro s H C _ hr
    simp only [newCell, State.put]
    have hc : (s.cells.set! r C)[s.region]? = s.cells[s.region]? := by simp [Ne.symm hr.1]
    rw [hc]
    cases s.cells[s.region]? <;> simp only [Res.put, State.put, set!_comm _ (Ne.symm hr.1)]
  · intro s _ hr
    unfold newCell
    split
    · rename_i bs hb
      refine ⟨rfl, by simp [hr.1], ?_, rfl, ?_, fun _ _ _ => rfl, fun _ _ _ _ h => h, ?_,
        ⟨rfl, by simp⟩, List.prefix_refl _, List.prefix_refl _,
        ⟨fun q ne => ⟨rfl, by simp [Ne.symm ne]⟩, ?_⟩⟩
      · intro a ha
        rw [cellAt_push hb]
        split
        · rename_i eq
          exact
            False.elim
              (away.reads a
                (outside a
                  (by
                    rw [eq]; exact hr))
                ha)
        · rfl
      · intro a ha
        rw [cellAt_push hb]
        split <;> simp_all
      · intro a ⟨old, found⟩
        refine ⟨old, ?_⟩
        rw [cellAt_push hb]
        split
        · rename_i fresh
          subst a
          simp [State.cellAt, hb] at found
        · exact found
      · intro a b found
        refine ⟨b.value, ?_⟩
        rw [cellAt_push hb]
        split
        · rename_i fresh
          subst a
          simp [State.cellAt, hb] at found
        · exact found
    · exact Preserves.refl r R s
  · intro s hs hr
    unfold newCell
    split
    · rename_i bs hb
      refine ⟨outside _ hr, hs.handed, hs.supplied, ?_⟩
      intro source target sourceAllowed edge
      cases edge with
      | obj ho hn => exact hs.closed _ _ sourceAllowed (.obj ho hn)
      | @cell a old target hc hn =>
        rw [cellAt_push hb] at hc
        split at hc
        · cases hc; exact safe target hn
        · exact hs.closed _ _ sourceAllowed (.cell hc hn)
    · exact hs
  · intro s _ _ roots
    unfold newCell
    split <;> exact ⟨roots.queued, roots.errors⟩

theorem reachFrame_newCells {r R cells A} (away : Away r R A)
    (outside : ∀ a, Runs G r a.region → A (.cell a)) (bs : List (Name × Binding))
    (safe : ∀ p ∈ bs, ∀ n ∈ p.2.nodes, A n) :
    ReachFrame G r R cells A (fun frame => ∀ p ∈ frame, A (.cell p.2)) (newCells bs : M W _) := by
  induction bs with
  | nil => exact reachFrame_pure r R cells A [] (by simp)
  | cons head tail ih =>
    obtain ⟨x, b⟩ := head
    simp only [newCells]
    apply (reachFrame_newCell away outside b (safe _ List.mem_cons_self)).bind
    intro a ha
    apply (ih fun p hp => safe p (List.mem_cons_of_mem _ hp)).bind
    intro frame hf
    apply reachFrame_pure r R cells A
    intro p hp
    rcases List.mem_cons.mp hp with rfl | hp
    · exact ha
    · exact hf p hp

theorem reachFrame_declare {r R cells A} (away : Away r R A)
    (outside : ∀ a, Runs G r a.region → A (.cell a)) (env : Env) (bs : List (Name × Binding))
    (henv : Env.Safe A env) (safe : ∀ p ∈ bs, ∀ n ∈ p.2.nodes, A n) :
    ReachFrame G r R cells A (fun env' => ∀ n ∈ env'.nodes, A n) (declare env bs : M W Env) := by
  unfold declare
  apply (reachFrame_newCells away outside bs safe).bind
  intro frame hf
  apply reachFrame_pure r R cells A
  intro n hn
  simp only [Env.nodes, List.map_append, List.mem_append, List.mem_map] at hn
  rcases hn with ((⟨p, hp, rfl⟩ | ⟨p, hp, rfl⟩) | hn)
  · exact hf p hp
  · exact henv _ (List.mem_append_left _ (List.mem_map.mpr ⟨p, hp, rfl⟩))
  · exact henv _ (List.mem_append_right _ (List.mem_append.mpr (hn.imp List.mem_map.mpr id)))

theorem Env.Safe.lookup {A : HeapNode → Prop} {env : Env} (safe : Env.Safe A env)
    {name : Name} {a : Addr} (ha : env.vars.lookup name = some a) : A (.cell a) :=
  safe _ (List.mem_append_left _ (List.mem_map.mpr ⟨(name, a), lookup_mem ha, rfl⟩))

theorem Env.Safe.capture {A : HeapNode → Prop} {env : Env} (safe : Env.Safe A env)
    (names : List Name) : Env.Safe A (env.capture names) := by
  intro node h
  rcases List.mem_append.mp h with cells | this
  · obtain ⟨p, hp, rfl⟩ := List.mem_map.mp cells
    obtain ⟨name, _, mapped⟩ := List.mem_filterMap.mp hp
    cases found : env.vars.lookup name with
    | none => simp [found] at mapped
    | some addr =>
      simp only [found, Option.map_some, Option.some.injEq] at mapped
      subst p
      exact safe.lookup found
  · exact safe _ (List.mem_append_right _ this)

theorem Env.Safe.this {A : HeapNode → Prop} {env : Env} (safe : Env.Safe A env) :
    SafeVal A env.this := fun node hn =>
  safe node (List.mem_append_right _ (List.mem_append_right _ hn))

theorem Env.Safe.setThis {A : HeapNode → Prop} {env : Env} (safe : Env.Safe A env)
    {this : Val} (hs : SafeVal A this) : Env.Safe A { env with this } := by
  intro node h
  rcases List.mem_append.mp h with cells | recv
  · exact safe node (List.mem_append_left _ cells)
  · rcases List.mem_append.mp recv with home | recv
    · exact safe node (List.mem_append_right _ (List.mem_append_left _ home))
    · exact hs node recv

theorem Env.Safe.home {A : HeapNode → Prop} {env : Env} (safe : Env.Safe A env) {home : Addr}
    (found : env.home = some home) : A (.obj home) :=
  safe _ (by simp [Env.nodes, found])

theorem Env.Safe.setHome {A : HeapNode → Prop} {env : Env} (safe : Env.Safe A env)
    (home : Option Addr) (hs : ∀ a ∈ home, A (.obj a)) :
    Env.Safe A { env with home } := by
  intro node h
  simp only [Env.nodes, List.mem_append, List.mem_map] at h ⊢
  rcases h with cells | ⟨a, ha, rfl⟩ | recv
  · exact safe _ (List.mem_append_left _ (List.mem_map.mpr cells))
  · exact hs a (by simpa using ha)
  · exact safe _ (List.mem_append_right _ (List.mem_append_right _ recv))

theorem reachFrame_selfScope {r R cells A} (away : Away r R A)
    (outside : ∀ a, Runs G r a.region → A (.cell a)) (env : Env) (self : Bool) (name : Name)
    (safe : Env.Safe A env) :
    ReachFrame G r R cells A (fun e => ∀ node ∈ e.nodes, A node)
      (selfScope env self name : M W Env) := by
  cases self
  · exact reachFrame_pure r R cells A env safe
  · apply reachFrame_declare away outside env _ safe
    intro p hp n hn
    rcases List.mem_singleton.mp hp with rfl
    cases hn

theorem reachFrame_initVar {r R cells A} (away : Away r R A) (env : Env) (name : Name) (v : Val)
    (safe : Env.Safe A env) (hv : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (initVar env name v : M W Unit) := by
  unfold initVar
  split
  · rename_i address resolved
    exact reachFrame_setCell away _ (safe.lookup resolved) v hv
  · exact reachFrame_unknown r R cells A _ _

theorem reachFrame_initSelf {r R cells A} (away : Away r R A) (env : Env) (self : Bool)
    (name : Name) (v : Val) (safe : Env.Safe A env) (hv : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (initSelf env self name v : M W Unit) := by
  cases self
  · exact reachFrame_pure r R cells A () trivial
  · exact reachFrame_initVar away env name v safe hv

theorem reachFrame_errorValue {r R cells A P} (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A P (throwVal v : M W α) :=
  ReachFrame.of_frames (frames_throwVal r R v) (fun _ _ _ roots => roots) (fun _ hs _ => ⟨safe, hs⟩)

theorem reachFrame_typeError {r R cells A P} (why : String) :
    ReachFrame G r R cells A P (throwErr .type why : M W α) :=
  reachFrame_errorValue (.error .type why) (fun _ hn => by cases hn)

theorem reachFrame_fuel {r R cells A P} : ReachFrame G r R cells A P (outOfFuel : M W α) :=
  ReachFrame.of_frames (frames_outOfFuel r R) (fun _ _ _ _ => trivial) fun _ _ _ => trivial

private theorem ReachFrame.bind_stateRead {β : Type} {r R cells A} {P : β → Prop} {Q : α → Prop}
    {read : State W → β} {next : β → M W α}
    (before :
      ReachFrame G r R cells A P
        (do
          pure (read (← getState)) : M W β))
    (after : ∀ b, P b → ReachFrame G r R cells A Q (next b)) :
    ReachFrame G r R cells A Q
      (do
        next (read (← getState))) := by
  simpa only [bind_assoc, pure_bind] using before.bind after

theorem reachFrame_cellAt {r R cells A} (away : Away r R A) (a : Addr) (accessible : A (.cell a)) :
    ReachFrame G r R cells A (fun value => ∀ b ∈ value, ∀ n ∈ b.nodes, A n)
      (do
        pure ((← getState).cellAt a) : M W (Option Binding)) := by
  constructor
  · intro s H C _ _
    have outside : a.region ≠ r := away.region _ accessible
    have same : (s.put r H C).cellAt a = s.cellAt a := by
      rw [State.cellAt_put, ite_eq_right outside]
    simp only [M.bind_apply, getState]
    rw [same]
    rfl
  · intro s _ _
    exact Preserves.refl r R s
  · intro s hs _
    refine ⟨?_, hs⟩
    intro b hb n hn
    exact hs.closed _ _ accessible (.cell hb hn)
  · exact fun _ _ _ roots => roots

/-- The same allocation capability covers abrupt exits at every result type. -/
abbrev NativeErrorsFramed (W : World) (G : Nat → Prop) (r : Nat) (R : Addr → Prop)
    (cells : List (Option Addr)) (A : HeapNode → Prop) : Prop :=
  ∀ {α : Type} {P : α → Prop} (kind : NativeErrorKind) (message : Error.NativeMessage),
    ReachFrame G r R cells A P (Error.raiseNative kind message : M W α)

/-- Only the resolved cell must be in the envelope; other bindings in
the environment may include the protected argument. -/
theorem reachFrame_resolvedReadVar {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A) {env : Env} {x : Name} {a : Addr}
    (found : env.vars.lookup x = some a) (allowed : A (.cell a)) :
    ReachFrame G r R cells A (SafeVal A) (readVar env x : M W Val) := by
  unfold readVar
  rw [found]
  let next : Option Binding → M W Val
    | some { value := some v, .. } => pure v
    | some { value := none, .. } => Error.raiseNative .reference s!"cannot access '{x}' before initialization"
    | none =>
      match W.errorRealm with
      | none => throwErr .reference s!"cannot access '{x}' before initialization"
      | some _ => unknown "model: missing binding cell"
  apply (reachFrame_cellAt away a allowed).bind_stateRead (next := next)
  intro b hb
  cases b with
  | none =>
    simp only [next]
    split
    · exact reachFrame_errorValue _ (fun _ hn => by cases hn)
    · exact reachFrame_unknown r R cells A _ _
  | some b =>
    rcases b with ⟨value, mutable⟩
    cases value with
    | none => exact errors .reference _
    | some v =>
      exact
        reachFrame_pure r R cells A v (fun n hn => hb _ rfl n (by simpa [Binding.nodes] using hn))

theorem reachFrame_readVar {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A) (env : Env) (x : Name)
    (safe : Env.Safe A env) :
    ReachFrame G r R cells A (SafeVal A) (readVar env x : M W Val) := by
  cases found : env.vars.lookup x with
  | none => rw [readVar, found]; exact reachFrame_errorValue (.error .reference _) (fun _ hn => by cases hn)
  | some a => exact reachFrame_resolvedReadVar away errors found (safe.lookup found)

/-- A failed resolved read never enters either continuation, including when
constructing the native ReferenceError stops. -/
theorem readVar_failed_bind {env : Env} {x : Name} {a : Addr} {s : State W}
    (found : env.vars.lookup x = some a) (dead : (s.cellAt a).bind Binding.value = none)
    (f g : Val → M W α) : (readVar env x >>= f) s = (readVar env x >>= g) s := by
  simp only [readVar, found, M.bind_apply, getState]
  cases cell : s.cellAt a with
  | none => cases W.errorRealm <;> rfl
  | some b =>
    rcases b with ⟨v, writable⟩
    simp [cell] at dead
    subst v
    exact congrFun ((Error.raiseNative_bind .reference _ f).trans (Error.raiseNative_bind .reference _ g).symm) s

theorem reachFrame_writeVar {r R cells A} (away : Away r R A) (env : Env) (x : Name) (v : Val)
    (safe : Env.Safe A env) (hv : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (writeVar env x v : M W Unit) := by
  have reference why :
    ReachFrame G r R cells A (fun _ => True) (throwErr .reference why : M W Unit) :=
    reachFrame_errorValue (.error .reference why) (fun _ hn => by cases hn)
  unfold writeVar
  cases found : env.vars.lookup x with
  | none => exact reference _
  | some a =>
    have ha := safe.lookup found
    simp only []
    let next : Option Binding → M W Unit
      | some { value := some _, mutable := true } => setCell a v
      | some { value := some _, mutable := false } =>
        throwErr .type "assignment to constant variable"
      | _ => throwErr .reference s!"cannot access '{x}' before initialization"
    apply (reachFrame_cellAt away a ha).bind_stateRead (next := next)
    intro b _
    cases b with
    | none => exact reference _
    | some old =>
      rcases old with ⟨value, mutable⟩
      cases value with
      | none => exact reference _
      | some v' =>
        cases mutable
        · exact reachFrame_typeError _
        · exact reachFrame_setCell away a ha v hv

private theorem reachFrame_boundCells {r R cells A} (away : Away r R A) (env : Env) (xs : List Name)
    (safe : Env.Safe A env) :
    ReachFrame G r R cells A (fun bs => ∀ p ∈ bs, ∀ n ∈ p.2.nodes, A n)
      (do
        pure (boundCells (← getState) env xs) : M W (List (Name × Binding))) := by
  constructor
  · intro s H C _ _
    have same : boundCells (s.put r H C) env xs = boundCells s env xs := by
      unfold boundCells
      congr 1
      funext name
      cases found : env.vars.lookup name with
      | none => rfl
      | some a =>
        have outside : a.region ≠ r := away.region _ (safe.lookup found)
        let rest (b : Binding) : Option (Name × Binding) := some (name, b)
        change ((s.put r H C).cellAt a).bind rest = (s.cellAt a).bind rest
        rw [State.cellAt_put, ite_eq_right outside]
    simp only [M.bind_apply, getState]
    rw [same]
    rfl
  · intro s _ _
    exact Preserves.refl r R s
  · intro s hs _
    refine ⟨?_, hs⟩
    intro p hp node hn
    obtain ⟨name, _, hp⟩ := List.mem_filterMap.mp hp
    cases he : env.vars.lookup name with
    | none => simp [he] at hp
    | some a =>
      cases hc : s.cellAt a with
      | none => simp [he, hc] at hp
      | some b =>
        have eq : (name, b) = p := by simpa [he, hc] using hp
        subst p
        exact hs.closed _ _ (safe.lookup he) (.cell hc hn)
  · exact fun _ _ _ roots => roots

theorem reachFrame_copyBindings {r R cells A} (away : Away r R A)
    (outside : ∀ a, Runs G r a.region → A (.cell a)) (env : Env) (xs : List Name)
    (safe : Env.Safe A env) :
    ReachFrame G r R cells A (fun env' => ∀ n ∈ env'.nodes, A n) (copyBindings env xs : M W Env) :=
  (reachFrame_boundCells away env xs safe).bind_stateRead fun bs hb =>
    reachFrame_declare away outside env bs safe hb

theorem reachFrame_addPrototype {r R cells A} {kind : FuncKind} (away : Away r R A)
    (root : A (.obj kind.instanceProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (a : Addr) (ha : A (.obj a)) :
    ReachFrame G r R cells A (fun _ => True) (addPrototype a kind : M W Unit) := by
  unfold addPrototype
  apply (allocate _ ?_).bind
  · intro p hp
    apply reachFrame_initializeObj away a ha
    intro o node hn
    simp [Obj.nodes, Property.nodes, Val.nodes] at hn ⊢
    rcases hn with h | h | rfl | h
    · exact Or.inl (Or.inl h)
    · exact Or.inl (Or.inr (Or.inl h))
    · exact Or.inr hp
    · exact Or.inl (Or.inr (Or.inr h))
  · intro node hn
    by_cases normal : kind == .normal
    · simp [normal, Obj.nodes, Property.nodes, Val.nodes] at hn
      rcases hn with rfl | rfl
      · exact root
      · exact ha
    · simp [normal, Obj.nodes, Property.nodes, Val.nodes] at hn
      subst node
      exact root

theorem reachFrame_makeFuncWithScope {r R cells A} (away : Away r R A)
    (prototypeRoot : ∀ kind : FuncKind, A (.obj kind.instanceProto))
    (functionRoot : ∀ f : Func, A (.obj f.intrinsicProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (env : Env) (f : Func)
    (scope : ReachFrame G r R cells A (fun e => ∀ node ∈ Env.nodes e, A node) (selfScope env f.self f.name : M W Env)) (displayName : DisplayName := f.display) :
    ReachFrame G r R cells A (SafeVal A) (makeFunc env f displayName : M W Val) := by
  unfold makeFunc
  apply scope.bind
  intro e he
  apply (allocate _ ?_).bind
  · intro a ha
    have proto :
      ReachFrame G r R cells A (fun _ => True)
        (if f.kind.hasOwnPrototype then addPrototype a f.kind else pure () : M W Unit) := by
      split
      · exact reachFrame_addPrototype away (prototypeRoot _) allocate a ha
      · exact reachFrame_pure r R cells A () trivial
    apply proto.bind
    intro _ _
    exact
      (reachFrame_initSelf away e f.self f.name (.obj a) he (safeVal_obj.2 ha)).bind fun _ _ =>
        reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
  · intro node hn
    cases displayName <;>
      simp [Obj.nodes, DisplayName.property, Property.nodes, Val.nodes, Code.nodes] at hn
    all_goals
      rcases hn with rfl | captures
      · exact functionRoot f
      · have closed := Env.Safe.capture he f.closes
        split at captures
        · exact Env.Safe.setHome closed none (by simp) node captures
        · exact closed node captures

theorem reachFrame_makeFunc {r R cells A} (away : Away r R A)
    (outside : ∀ a, Runs G r a.region → A (.cell a))
    (prototypeRoot : ∀ kind : FuncKind, A (.obj kind.instanceProto))
    (functionRoot : ∀ f : Func, A (.obj f.intrinsicProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (env : Env) (safe : Env.Safe A env) (f : Func) (displayName : DisplayName := f.display) :
    ReachFrame G r R cells A (SafeVal A) (makeFunc env f displayName : M W Val) :=
  reachFrame_makeFuncWithScope away prototypeRoot functionRoot allocate env f
    (reachFrame_selfScope away outside env f.self f.name safe) displayName

private theorem ReachFrame.forM {r R cells A} {α : Type} {f : α → M W PUnit} (xs : List α)
    (step : ∀ x ∈ xs, ReachFrame G r R cells A (fun _ => True) (f x)) :
    ReachFrame G r R cells A (fun _ => True) (xs.forM f) := by
  induction xs with
  | nil => exact reachFrame_pure r R cells A () trivial
  | cons x xs ih =>
    exact
      (step x List.mem_cons_self).bind fun _ _ => ih fun x hx => step x (List.mem_cons_of_mem _ hx)

theorem reachFrame_enterBlock {r R cells A} (away : Away r R A)
    (outside : ∀ a, Runs G r a.region → A (.cell a))
    (prototypeRoot : ∀ kind : FuncKind, A (.obj kind.instanceProto))
    (functionRoot : ∀ f : Func, A (.obj f.intrinsicProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (env : Env) (safe : Env.Safe A env) (body : List Stmt) :
    ReachFrame G r R cells A (fun env' => ∀ node ∈ env'.nodes, A node)
      (enterBlock env body : M W Env) := by
  unfold enterBlock
  apply (reachFrame_declare away outside env _ safe ?_).bind
  · intro e he
    apply (ReachFrame.forM (funDecls body) ?_).bind
    · intro _ _
      exact reachFrame_pure r R cells A e he
    · intro f _
      apply (reachFrame_makeFunc away outside prototypeRoot functionRoot allocate e he f).bind
      intro v hv
      exact reachFrame_initVar away e f.name v he hv
  · intro p hp node hn
    obtain ⟨⟨name, mutable⟩, _, rfl⟩ := List.mem_map.mp hp
    cases hn

theorem literalArray_nodes {A : HeapNode → Prop} (root : A (.obj arrayProto)) (vs : List Val)
    (h : ∀ v ∈ vs, SafeVal A v) : ∀ node ∈ (arrayObject vs).nodes, A node := by
  intro node hn
  simp only [arrayObject, Obj.array_nodes, List.mem_cons, List.mem_nil_iff, or_false,
    List.mem_flatMap, List.mem_append, List.mem_map] at hn
  rcases hn with rfl | ⟨p, hmem, hnode⟩
  · exact root
  · rcases hmem with ⟨item, hitem, rfl⟩ | hlength
    · exact h item.1 (List.fst_mem_of_mem_zipIdx hitem) node hnode
    · subst p
      cases hnode

private theorem fixedParameterBindings_safe {A : HeapNode → Prop} (names : List Name)
    (args : List Val) (ha : ∀ arg ∈ args, SafeVal A arg) :
    ∀ p ∈ fixedParameterBindings names args, ∀ node ∈ p.2.nodes, A node := by
  intro p hp node hn
  obtain ⟨⟨_, i⟩, _, rfl⟩ := List.mem_map.mp hp
  have arg : SafeVal A (args.getD i .undef) := by
    rw [List.getD_eq_getElem?_getD]
    cases h : args[i]? with
    | none => exact fun _ hn => by cases hn
    | some v => exact ha v (List.mem_of_getElem? h)
  exact arg node (by simpa [Binding.nodes] using hn)

private theorem reachFrame_parameterBindings {r R cells A} (root : A (.obj arrayProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (f : Func) (args : List Val) (ha : ∀ arg ∈ args, SafeVal A arg) :
    ReachFrame G r R cells A (fun ps => ∀ p ∈ ps, ∀ node ∈ p.2.nodes, A node)
      (parameterBindings f args : M W (List (Name × Binding))) := by
  cases f <;> try exact reachFrame_pure r R cells A _ (fixedParameterBindings_safe _ args ha)
  case withRest name kind self fixed rest body site =>
    unfold parameterBindings
    apply (allocate _ (literalArray_nodes root _ (fun v hv => ha v (List.mem_of_mem_drop hv)))).bind
    intro packed hp
    apply reachFrame_pure r R cells A _
    intro p pm node hn
    rcases List.mem_append.mp pm with ordinary | extra
    · exact fixedParameterBindings_safe fixed args ha p ordinary node hn
    · rcases List.mem_singleton.mp extra with rfl
      exact (safeVal_obj.mpr hp) node (by simpa [Binding.nodes] using hn)

private theorem strictArguments_nodes {A : HeapNode → Prop} (root : A (.obj objectProto))
    (vs : List Val) (h : ∀ v ∈ vs, SafeVal A v) :
    ∀ node ∈ (strictArgumentsObject vs).nodes, A node := by
  intro node hn
  simp only [strictArgumentsObject, Obj.strictArguments_nodes, List.mem_cons, List.mem_nil_iff, or_false,
    List.mem_flatMap, List.mem_append, List.mem_map] at hn
  rcases hn with rfl | ⟨p, hmem, hnode⟩
  · exact root
  · rcases hmem with ⟨item, _, rfl⟩ | extras
    · exact h item.1 (List.fst_mem_of_mem_zipIdx (by assumption)) node hnode
    · rcases extras with rfl | rfl | rfl <;> cases hnode

theorem reachFrame_enterFunction {r R cells A} (away : Away r R A)
    (outside : ∀ a, Runs G r a.region → A (.cell a))
    (prototypeRoot : ∀ kind : FuncKind, A (.obj kind.instanceProto))
    (functionRoot : ∀ f : Func, A (.obj f.intrinsicProto)) (arrayRoot : A (.obj arrayProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (f : Func) (closed : Env) (safe : Env.Safe A closed) (this : Val)
    (ht : SafeVal A this) (args : List Val) (ha : ∀ arg ∈ args, SafeVal A arg) (newTarget : Val)
    (safeTarget : SafeVal A newTarget) :
    ReachFrame G r R cells A (fun env' => ∀ node ∈ env'.nodes, A node)
      (enterFunction f closed this args newTarget : M W Env) := by
  unfold enterFunction
  have implicitSafe :
    ReachFrame G r R cells A (fun ps => ∀ p ∈ ps, ∀ node ∈ p.2.nodes, A node)
      (strictArgumentsBindings f args : M W (List (Name × Binding))) := by
    unfold strictArgumentsBindings
    split
    · apply (allocate _ (strictArguments_nodes (prototypeRoot .normal) args ha)).bind
      intro a aa
      apply reachFrame_pure r R cells A _
      intro p hp node hn
      obtain rfl := List.mem_singleton.mp hp
      exact (safeVal_obj.mpr aa) node (by simpa [Binding.nodes] using hn)
    · exact reachFrame_pure r R cells A [] (by simp)
  apply implicitSafe.bind
  intro implicitArgs safeArgs
  apply (reachFrame_parameterBindings arrayRoot allocate f args ha).bind
  intro bindings bindingsSafe
  apply (reachFrame_declare away outside _ _ (safe.setThis ?_) ?_).bind
  · intro e he
    exact reachFrame_enterBlock away outside prototypeRoot functionRoot allocate e he f.body
  · split
    · exact safe.this
    · exact ht
  · intro p hp node hn
    rcases List.mem_append.mp hp with ordinary | target
    · rcases List.mem_append.mp ordinary with ordinary | extra
      · rcases List.mem_append.mp ordinary with params | vars
        · exact bindingsSafe p params node hn
        · obtain ⟨_, _, rfl⟩ := List.mem_map.mp vars
          cases hn
      · exact safeArgs p extra node hn
    · unfold newTargetBindings at target
      split at target
      · rcases List.mem_singleton.mp target with rfl
        exact safeTarget node (by simpa [Binding.nodes] using hn)
      · cases target

end CoreJS

end
