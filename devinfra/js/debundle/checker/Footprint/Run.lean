module

public import Checker.Footprint.Probe
public import Checker.Statement.HostFree
import CoreJS.Runtime.GuardedPropertyWrite

public section

/-! A computation together with everything it reads and writes.

`Run s m` is found by following `m` from one probe state `s`, but it speaks
about every state that looks like `s` at the points in `reads`. In each of
them `m` has the same outcome and applies the same edits. An operation that
could consult the host has no `Run`, except for a host read whose answer is
itself one of the points. -/

namespace Debundle.Checker.Footprint

open CoreJS HostFree

variable {α β : Type} {s : Probe}

inductive Outcome (α : Type) where
  | ok (v : α)
  | throw (v : Val)
  | fuel

@[expose] def Outcome.at {w : World} (o : Outcome α) (t : State w) : Res w α :=
  match o with
  | .ok v => .ok v t
  | .throw v => .throw v t
  | .fuel => .fuel

structure Run (s : Probe) (m : ∀ w, M w α) where
  reads : List Point
  edits : List Edit
  outcome : Outcome α
  runs : ∀ w (t : State w), t.region = s.region → Alike reads s.state t →
    FitsAll edits t ∧ (Answered reads t → m w t = outcome.at (runAll edits t))

/-- The same result, reached at `t`. -/
@[expose] def moved {w : World} (r : Res World.probe α) (t : State w) : Res w α :=
  match r with
  | .ok v _ => .ok v t
  | .throw v _ => .throw v t
  | .unknown why _ => .unknown why t
  | .fuel => .fuel
  | .violated p => .violated p

/-- `m` neither inspects nor changes the state, and gives the same outcome
as the probe's `m₀`. -/
@[expose] def Blind {w : World} (m₀ : M World.probe α) (m : M w α) : Prop := ∀ s t, m t = moved (m₀ s) t

section Blind

variable {w : World}

theorem blind_pure (v : α) : Blind (w := w) (pure v) (pure v) := fun _ _ => rfl

theorem blind_throw (v : Val) : Blind (α := α) (w := w) (throwVal v) (throwVal v) := fun _ _ => rfl

theorem blind_unknown (why : String) : Blind (α := α) (w := w) (unknown why) (unknown why) := fun _ _ => rfl

theorem blind_lift (x : Except Abort α) : Blind (w := w) (lift x) (lift x) := by
  rcases x with (_ | _ | _) | _ <;> exact fun _ _ => rfl

theorem Blind.bind {m₀ : M World.probe α} {m : M w α} {g₀ : α → M World.probe β} {g : α → M w β}
    (h : Blind m₀ m) (next : ∀ v, Blind (g₀ v) (g v)) : Blind (m₀ >>= g₀) (m >>= g) := by
  intro s t
  rw [M.bind_apply, M.bind_apply, h s t]
  cases m₀ s with
  | ok v u => exact next v u t
  | _ => rfl

end Blind

/-- Reads repeat constantly; add only the new ones. This scans `ps` once for
each member of `qs`, so pass the shorter list second. -/
def merge (ps qs : List Point) : List Point :=
  qs.foldl (fun acc p => if p ∈ acc then acc else p :: acc) ps

theorem mem_merge {ps qs : List Point} {p : Point} : p ∈ merge ps qs ↔ p ∈ ps ∨ p ∈ qs := by
  induction qs generalizing ps with
  | nil => simp [merge]
  | cons q qs ih =>
    change p ∈ merge (if q ∈ ps then ps else q :: ps) qs ↔ _
    rw [ih]
    split <;> simp only [List.mem_cons]
    · constructor
      · rintro (h | h) <;> simp [h]
      · rintro (h | rfl | h) <;> simp [*]
    · constructor
      · rintro ((h | h) | h) <;> simp [h]
      · rintro (h | h | h) <;> simp [h]

namespace Run

def cast {m m' : ∀ w, M w α} (a : Run s m)
    (same : ∀ w (t : State w), t.region = s.region → Alike a.reads s.state t → m' w t = m w t) : Run s m' :=
  ⟨a.reads, a.edits, a.outcome, fun w t region agree =>
    ⟨(a.runs w t region agree).1, fun host => (same w t region agree).trans ((a.runs w t region agree).2 host)⟩⟩

/-- The second half runs from the state the first one leaves. What it reads
there is traced back to the points the first half does not itself settle. -/
def bind {m : ∀ w, M w α} {g : ∀ w, α → M w β} (a : Run s m)
    (next : ∀ v, Search (Run (s.runAll a.edits) (fun w => g w v))) :
    Search (Run s (fun w => m w >>= g w)) :=
  match h : a.outcome with
  | .ok v => do
    let b ← next v
    return ⟨merge (b.reads.flatMap (beforeAll a.edits)) a.reads, a.edits ++ b.edits, b.outcome, by
      intro w t region agree
      have first := a.runs w t region (agree.mono fun p mem => mem_merge.mpr (.inr mem))
      have fits := (a.runs _ s.state s.state_region (.refl _ _)).1
      have second := b.runs w (runAll a.edits t) (by simp [region]) fun p mem => by
        rw [s.runAll_state]
        exact alikeAll fits first.1 fun q inner =>
          agree q (mem_merge.mpr (.inl (List.mem_flatMap.mpr ⟨p, mem, inner⟩)))
      refine ⟨fitsAll_append.mpr ⟨first.1, second.1⟩, fun host => ?_⟩
      rw [M.bind_apply, first.2 (host.mono fun p mem => mem_merge.mpr (.inr mem)), h, runAll_append]
      exact second.2 (host.mono fun p mem => mem_merge.mpr (.inl mem)).after⟩
  | .throw v => return ⟨a.reads, a.edits, .throw v, fun w t region agree =>
      ⟨(a.runs w t region agree).1, fun host => by rw [M.bind_apply, (a.runs w t region agree).2 host, h]; rfl⟩⟩
  | .fuel => return ⟨a.reads, a.edits, .fuel, fun w t region agree =>
      ⟨(a.runs w t region agree).1, fun host => by rw [M.bind_apply, (a.runs w t region agree).2 host, h]; rfl⟩⟩

def ret (v : α) : Run s (fun w => (pure v : M w α)) := ⟨[], [], .ok v, fun _ _ _ _ => ⟨trivial, fun _ => rfl⟩⟩

def ofBlind {m : ∀ w, M w α} (h : ∀ w, Blind (m World.probe) (m w)) : Search (Run s m) :=
  match out : m World.probe s.base with
  | .ok v _ => return ⟨[], [], .ok v, fun w t _ _ => ⟨trivial, fun _ => by rw [h w s.base t, out]; rfl⟩⟩
  | .throw v _ => return ⟨[], [], .throw v, fun w t _ _ => ⟨trivial, fun _ => by rw [h w s.base t, out]; rfl⟩⟩
  | .fuel => return ⟨[], [], .fuel, fun w t _ _ => ⟨trivial, fun _ => by rw [h w s.base t, out]; rfl⟩⟩
  | .unknown .. | .violated _ => failure

/-- `bind`, for a continuation that ignores the state. It runs at `s`, so
the edits need not be applied. -/
def then_ {m : ∀ w, M w α} {g : ∀ w, α → M w β} (a : Run s m)
    (h : ∀ v w, Blind (g World.probe v) (g w v)) : Search (Run s (fun w => m w >>= g w)) :=
  match first : a.outcome with
  | .ok v =>
    have after {w} {t : State w} (region : t.region = s.region) (agree : Alike a.reads s.state t) (host : Answered a.reads t) :
        (m w >>= g w) t = moved (g World.probe v s.base) (runAll a.edits t) := by
      rw [M.bind_apply, (a.runs w t region agree).2 host, first]
      exact h v w s.base _
    match last : g World.probe v s.base with
    | .ok x _ => return ⟨a.reads, a.edits, .ok x, fun w t region agree =>
        ⟨(a.runs w t region agree).1, fun host => by rw [after region agree host, last]; rfl⟩⟩
    | .throw x _ => return ⟨a.reads, a.edits, .throw x, fun w t region agree =>
        ⟨(a.runs w t region agree).1, fun host => by rw [after region agree host, last]; rfl⟩⟩
    | .fuel => return ⟨a.reads, a.edits, .fuel, fun w t region agree =>
        ⟨(a.runs w t region agree).1, fun host => by rw [after region agree host, last]; rfl⟩⟩
    | .unknown .. | .violated _ => failure
  | .throw x => return ⟨a.reads, a.edits, .throw x, fun w t region agree =>
      ⟨(a.runs w t region agree).1, fun host => by rw [M.bind_apply, (a.runs w t region agree).2 host, first]; rfl⟩⟩
  | .fuel => return ⟨a.reads, a.edits, .fuel, fun w t region agree =>
      ⟨(a.runs w t region agree).1, fun host => by rw [M.bind_apply, (a.runs w t region agree).2 host, first]; rfl⟩⟩

/-- Take one of two known branches. -/
def branch {c : Prop} [Decidable c] {m m' : ∀ w, M w α} (yes : c → Search (Run s m))
    (no : ¬c → Search (Run s m')) : Search (Run s (fun w => if c then m w else m' w)) :=
  if h : c then do return (← yes h).cast fun _ _ _ _ => by rw [ite_eq_left h]
  else do return (← no h).cast fun _ _ _ _ => by rw [ite_eq_right h]

end Run

def compose {α β : Type} {m : ∀ w, M w α} {g : ∀ w, α → M w β}
    (first : Search (Run s m))
    (next : ∀ (v : α) {s : Probe}, Search (Run s (fun w => g w v))) :
    Search (Run s (fun w => m w >>= g w)) := do
  (← first).bind fun v => next v

/-! ## Stores -/

private theorem sized {α : Type} {rows : Array (Array α)} {r n : Nat}
    (size : (rows[r]?).map Array.size = some n) : ∃ h : r < rows.size, (rows[r]).size = n := by
  obtain ⟨row, found, eq⟩ := Option.map_eq_some_iff.mp size
  obtain ⟨h, rfl⟩ := Array.getElem?_eq_some_iff.mp found
  exact ⟨h, eq⟩

theorem alloc_next {w : World} {t : State w} {n : Nat} (o : Obj)
    (size : (t.heap[t.region]?).map Array.size = some n) :
    alloc o t = .ok ⟨t.region, n⟩ ((Edit.alloc ⟨t.region, n⟩ o).run t) := by
  obtain ⟨h, eq⟩ := sized size
  rw [alloc_eq_inPlace]
  simp only [allocInPlace, h, ↓reduceDIte, eq]
  rfl

private theorem newCell_next {w : World} {t : State w} {n : Nat} (b : Binding)
    (size : (t.cells[t.region]?).map Array.size = some n) :
    newCell b t = .ok ⟨t.region, n⟩ ((Edit.bind ⟨t.region, n⟩ b).run t) := by
  obtain ⟨h, eq⟩ := sized size
  rw [newCell_eq_inPlace]
  simp only [newCellInPlace, h, ↓reduceDIte, eq]
  rfl

/-- A new object takes the next address of the current region, whatever the
region's earlier objects now hold. -/
def alloc? (o : Obj) : Search (Run s (fun w => (alloc o : M w Addr))) :=
  match row : (s.objects? s.region).map Array.size with
  | none => failure
  | some n => return ⟨[.objectCount s.region], [.alloc ⟨s.region, n⟩ o], .ok ⟨s.region, n⟩, by
      intro w t region agree
      have size := (agree.objectCount (by simp)).trans (s.state_heap _ ▸ row)
      exact ⟨⟨size, trivial⟩, fun _ => region ▸ alloc_next o (region ▸ size)⟩⟩

def newCell? (b : Binding) : Search (Run s (fun w => (newCell b : M w Addr))) :=
  match row : (s.bindings? s.region).map Array.size with
  | none => failure
  | some n => return ⟨[.bindingCount s.region], [.bind ⟨s.region, n⟩ b], .ok ⟨s.region, n⟩, by
      intro w t region agree
      have size := (agree.bindingCount (by simp)).trans (s.state_cells _ ▸ row)
      exact ⟨⟨size, trivial⟩, fun _ => region ▸ newCell_next b (region ▸ size)⟩⟩

def object? (a : Addr) : Search (Run s (fun w => (getNonProxyObj a : M w Obj))) :=
  match found : s.objAt a with
  | none => failure
  | some o =>
    if plain : o.proxy = none then
      return ⟨[.object a], [], .ok o, fun w t _ agree => ⟨trivial, fun _ => by
        have here := (agree.object (a := a) (by simp)).trans (s.state_objAt a ▸ found)
        simp only [getNonProxyObj, here, plain]; rfl⟩⟩
    else failure

def initVar? (env : Env) (x : Name) (v : Val) : Search (Run s (fun w => (initVar env x v : M w Unit))) :=
  match bound : env.vars.lookup x with
  | none => failure
  | some a => return ⟨[], [.assign a v], .ok (), fun w t _ _ =>
      ⟨⟨trivial, trivial⟩, fun _ => by simp only [initVar, bound]; rfl⟩⟩

private theorem modify_at {α : Type} (rows : Array (Array α)) (a : Addr) (f : α → α) {x : α}
    (found : (rows[a.region]?).bind (·[a.index]?) = some x) :
    rows.modify a.region (·.modify a.index f) = rows.modify a.region (·.modify a.index fun _ => f x) := by
  apply Array.ext_getElem?
  intro r
  simp only [Array.getElem?_modify]
  split
  · rename_i eq
    subst eq
    cases row : rows[a.region]? with
    | none => rfl
    | some xs =>
      simp only [row, Option.bind_some] at found
      simp only [Option.map_some, Option.some.injEq]
      apply Array.ext_getElem?
      intro i
      simp only [Array.getElem?_modify]
      split
      · rename_i eq; subst eq; simp [found]
      · rfl
  · rfl

theorem modifyObj_at {w : World} {t : State w} {a : Addr} {o : Obj} (here : t.objAt a = some o) (f : Obj → Obj) :
    modifyObj a f t = .ok () ((Edit.replace a (f o)).run t) := by
  simp only [modifyObj, modify_at t.heap a f here]
  rfl

def modifyObj? (a : Addr) (f : Obj → Obj) : Search (Run s (fun w => (modifyObj a f : M w Unit))) :=
  match found : s.objAt a with
  | none => failure
  | some o => return ⟨[.object a], [.replace a (f o)], .ok (), fun w t _ agree => by
      have here := (agree.object (a := a) (by simp)).trans (s.state_objAt a ▸ found)
      exact ⟨⟨by simp only [Edit.Fits, here, Option.isSome_some], trivial⟩, fun _ => modifyObj_at here f⟩⟩

/-! ## Composite operations -/

def newCells? : (bs : List (Name × Binding)) → (s : Probe) →
    Search (Run s (fun w => (newCells bs : M w (List (Name × Addr)))))
  | [], _ => return .ret []
  | (x, b) :: rest, s => do
    let first ← newCell? (s := s) b
    first.bind (g := fun w a => (do pure ((x, a) :: (← newCells rest)) : M w (List (Name × Addr)))) fun a => do
      (← newCells? rest _).then_ (g := fun w frame => (pure ((x, a) :: frame) : M w (List (Name × Addr)))) fun _ _ => blind_pure _

def declare? (env : Env) (bs : List (Name × Binding)) : Search (Run s (fun w => (declare env bs : M w Env))) := do
  (← newCells? bs s).then_ (g := fun w frame => (pure { env with vars := frame ++ env.vars } : M w Env)) fun _ _ => blind_pure _

private theorem filterMap_same {α β : Type} {f g : α → Option β} {xs : List α}
    (same : ∀ x ∈ xs, f x = g x) : xs.filterMap f = xs.filterMap g := by
  induction xs with
  | nil => rfl
  | cons x xs ih =>
    simp only [List.filterMap_cons, same x List.mem_cons_self, ih fun y h => same y (List.mem_cons_of_mem _ h)]

/-- CreatePerIterationEnvironment reads the old cells before allocating the fresh ones.
Read through the probe rather than materializing the full state on every iteration. -/
def copyBindings? (env : Env) (names : List Name) :
    Search (Run s (fun w => (copyBindings env names : M w Env))) := do
  let reads := (names.filterMap (env.vars.lookup ·)).map Point.binding
  let bindings := names.filterMap fun x => do
    let b ← s.cellAt (← env.vars.lookup x)
    pure (x, b)
  let fresh ← declare? (s := s) env bindings
  return ⟨merge fresh.reads reads, fresh.edits, fresh.outcome, fun w t region agree => by
    have same : boundCells t env names = bindings := by
      unfold boundCells bindings
      apply filterMap_same
      intro x mem
      cases here : env.vars.lookup x with
      | none => rfl
      | some a =>
        have cell : t.cellAt a = s.state.cellAt a := View.binding.inj
          (agree (.binding a) (mem_merge.mpr (.inr (List.mem_map.mpr
            ⟨a, List.mem_filterMap.mpr ⟨x, mem, here⟩, rfl⟩))))
        change (t.cellAt a >>= fun b => some (x, b)) = (s.cellAt a >>= fun b => some (x, b))
        rw [cell, s.state_cellAt]
    obtain ⟨fits, ran⟩ := fresh.runs w t region (agree.mono fun _ h => mem_merge.mpr (.inl h))
    refine ⟨fits, fun host => ?_⟩
    change declare env (boundCells t env names) t = _
    rw [same]
    exact ran (host.mono fun _ h => mem_merge.mpr (.inl h))⟩

private def addPrototype? (a : Addr) (kind : FuncKind) :
    Search (Run s (fun w => (addPrototype a kind : M w Unit))) := do
  let first ← alloc? (s := s) { proto := some kind.instanceProto, props :=
    if kind == .normal then [("constructor", .data (.obj a) true false true)] else [] }
  if here : a.region = s.region then
    let ran ← first.bind (g := fun w p => (modifyObj a fun o => { o with props :=
      o.props ++ [(PropertyKey.str "prototype", Property.data (.obj p) true false false)] } : M w Unit))
      fun _ => modifyObj? a _
    return ran.cast fun w t region _ => by
      simp only [addPrototype, M.bind_apply]
      cases ran : (alloc _ : M w Addr) t with
      | ok p u =>
        have same : u.region = t.region := by
          unfold alloc at ran; split at ran <;> cases ran; rfl
        simp only [initializeObj, same, region, here, ↓reduceIte]
      | _ => rfl
  else failure

/-- InstantiateFunctionObject: the closure is a new object, and captures
addresses without reading what they hold. -/
def makeFunc? (env : Env) (f : Func) (display : DisplayName := f.display) :
    Search (Run s (fun w => (makeFunc env f display : M w Val))) := do
  let scope : Run s (fun w => (selfScope env f.self f.name : M w Env)) ←
    Run.branch (fun _ => declare? env _) (fun _ => return .ret env)
  scope.bind (g := fun w (env : Env) => (do
      let closed : Env := env.capture f.closes
      let closed : Env := if f.kind == .normal then { closed with home := none } else closed
      let a ← alloc
        { proto := some f.intrinsicProto, code := some (.closure f closed []),
          props := [("length", .data (.num (Float.ofNat f.length)) false false true),
            ("name", display.property)] }
      (if f.kind.hasOwnPrototype then addPrototype a f.kind else pure ())
      initSelf env f.self f.name (.obj a)
      pure (.obj a) : M w Val)) fun env => do
    let object ← alloc? _
    object.bind fun a => do
      let proto ← Run.branch (fun _ => addPrototype? a f.kind) (fun _ => return .ret ())
      proto.bind fun _ => do
        let named : Run _ (fun w => (initSelf env f.self f.name (.obj a) : M w Unit)) ←
          Run.branch (fun _ => initVar? env f.name (.obj a)) (fun _ => return .ret ())
        named.then_ (g := fun w _ => (pure (.obj a) : M w Val)) fun _ _ => blind_pure _

private def hoist? (env : Env) : (fs : List Func) → (s : Probe) →
    Search (Run s (fun w => (fs.forM (fun f => do initVar env f.name (← makeFunc env f)) : M w Unit)))
  | [], _ => return .ret ()
  | f :: fs, s => do
    let one ← (← makeFunc? (s := s) env f).bind (g := fun _ v => initVar env f.name v) fun v => initVar? env f.name v
    one.bind (g := fun _ _ => fs.forM (fun f => do initVar env f.name (← makeFunc env f))) fun _ => hoist? env fs _

private def lexicals (ss : List Stmt) : List (Name × Binding) :=
  (lexDecls ss).map fun (x, mutable) => (x, { value := none, mutable })

/-- BlockDeclarationInstantiation. -/
def enterBlock? (env : Env) (ss : List Stmt) : Search (Run s (fun w => (enterBlock env ss : M w Env))) := do
  let frame ← declare? (s := s) env (lexicals ss)
  let ran ← frame.bind (g := fun w (env : Env) => (do
      (funDecls ss).forM fun f => do initVar env f.name (← makeFunc env f)
      pure env : M w Env)) fun env => do
    (← hoist? env (funDecls ss) _).then_ (g := fun w _ => (pure env : M w Env)) fun _ _ => blind_pure _
  return ran.cast fun _ _ _ _ => rfl

private def packRest? (f : Func) (args : List Val) :
    Search (Run s (fun w => (parameterBindings f args : M w (List (Name × Binding))))) :=
  match f with
  | .withRest _ _ _ fixed rest _ _ => do
    (← alloc? (s := s) (arrayObject (args.drop fixed.length))).then_ (g := fun w packed =>
      (return fixedParameterBindings fixed args ++ [(rest, { value := some (.obj packed), mutable := true : Binding })] :
        M w (List (Name × Binding))))
      fun _ _ => blind_pure _
  | .mk .. | .withDefaults .. | .opaque .. => return .ret _

/-- FunctionDeclarationInstantiation. -/
def enterFunction? (f : Func) (closed : Env) (this : Val) (args : List Val) (newTarget : Val := .undef) :
    Search (Run s (fun w => (enterFunction f closed this args newTarget : M w Env))) := do
  let implicitArgs : Run s (fun w => (strictArgumentsBindings f args : M w (List (Name × Binding)))) ←
    Run.branch
      (fun _ => do
        (← alloc? (s := s) (strictArgumentsObject args)).then_
          (g := fun w a => (return [((argumentsCell f).getD "arguments", { value := some (.obj a), mutable := true })] :
            M w (List (Name × Binding))))
          fun _ _ => blind_pure _)
      (fun _ => return .ret [])
  implicitArgs.bind (g := fun w implicitArgs => (do
      let params ← parameterBindings f args
      let vars := ((varNamesOf f.body).eraseDups.filter (!f.params.contains ·)).map fun x =>
        (x, { value := some .undef, mutable := true : Binding })
      let env ← declare { closed with this := if f.kind.isArrow then closed.this else this }
        (((params ++ vars) ++ implicitArgs) ++ newTargetBindings f newTarget)
      enterBlock env f.body : M w Env)) fun _ => do
    (← packRest? f args).bind fun _ => do
      (← declare? _ _).bind fun env => enterBlock? env f.body

/-! ## Properties -/

/-- DefinePropertyOrThrow on an object outside the realm's own region.
Root objects can be sealed by the host. -/
def defineOwn? (a : Addr) (k : PropertyKey) (d : Desc) (own : a.region ≠ 0) :
    Search (Run s (fun w => (defineOwn a k d : M w Unit))) := do
  (← object? a).bind (g := fun w original => ((
      if !original.extensible && (original.props.lookup k).isNone && !original.hasOwnIntegerIndex k then
        throwErr .type "cannot add property to a non-extensible object"
      else if original.array && k == .str "length" && d.value.isSome then
        unknown "array length value is changed"
      else if (ownIndexWrite original k).isNone then
        unknown "unsupported array or typed-array property definition"
      else do
        match ← lift (applyDesc (original.props.lookup k) d) with
        | some p => writeObj a fun o =>
            { o with props := defineOwnProps ((ownIndexWrite original k).getD none) o k p }
        | none => throwErr .type s!"cannot redefine property: {k}") : M w Unit)) fun original =>
    Run.branch (fun _ => Run.ofBlind fun _ => blind_throw _) fun _ =>
    Run.branch (fun _ => Run.ofBlind fun _ => blind_unknown _) fun _ =>
    Run.branch (fun _ => Run.ofBlind fun _ => blind_unknown _) fun _ => do
      (← Run.ofBlind fun _ => blind_lift (applyDesc (original.props.lookup k) d)).bind fun
        | some _ => do
          return (← modifyObj? a _).cast fun _ _ _ _ => congrFun (writeObj_of_region own _) _
        | none => Run.ofBlind fun _ => blind_throw _

def createData? (a : Addr) (k : PropertyKey) (v : Val) (own : a.region ≠ 0) :
    Search (Run s (fun w => (createData a k v : M w Unit))) :=
  defineOwn? a k _ own

/-- PutValue on an own writable data property. Use CoreJS array growth
and decline explicit length updates, typed arrays and proxies. -/
def setOwn? (n : Nat) (base key v : Val) :
    Search (Run s (fun w => (setProp (Machine.call n) base key v : M w Unit))) :=
  match base, key with
  | .obj a, .str text =>
    match text.toString? with
    | none => failure
    | some name =>
      if same : text = (name : JSString) then
        match found : s.objAt a with
        | none => failure
        | some o =>
          if ok : a.region ≠ 0 ∧ o.proxy = none ∧
              (o.array && ((.str name : PropertyKey) == .str "length")) = false ∧ o.integerView = none then
            match field : o.props.lookup (.str name), index : ownIndexWrite o (.str name) with
            | some (.data _ true e c), some growth =>
              let f := Obj.withWrite (Obj.replaceData growth name v e c)
              return ⟨[.object a], [.replace a (f o)], .ok (), fun w t _ agree => by
                have here := (agree.object (a := a) (by simp)).trans (s.state_objAt a ▸ found)
                refine ⟨⟨by simp only [Edit.Fits, here, Option.isSome_some], trivial⟩, fun _ => ?_⟩
                subst same
                refine (setProp_ownWritable _ _ _ here ok.2.1 ok.2.2.1 ok.2.2.2 index field).trans ?_
                rw [writeObj_of_region ok.1]
                exact modifyObj_at here f⟩
            | _, _ => failure
          else failure
      else failure
  | _, _ => failure

end Debundle.Checker.Footprint
end
