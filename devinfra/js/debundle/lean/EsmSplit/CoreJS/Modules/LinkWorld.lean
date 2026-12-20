module

public import EsmSplit.CoreJS.Modules.CheckedLink

@[expose] public section

/-! The linker constructs scopes and allocates hoisted functions. Its result
can be checked in one concrete world and transported to every initial host
state. No host step is used during linking. -/

namespace CoreJS.LinkedBehavior

/-- Instantiating a link snapshot changes its world state to the new world's
initial state and its presentation to `display`. Linking never reads the
presentation. The handed objects and all ordinary CoreJS fields are retained. -/
def linkState (w : World) (display : Display) (s : State World.probe) : State w where
  heap := s.heap
  cells := s.cells
  region := s.region
  out := s.out
  world := { state := w.init, handed := s.world.handed }
  display

variable {display : Display}

def transportResult {α : Type} (w : World) (display : Display) : Res World.probe α → Res w α
  | .ok a s => .ok a (linkState w display s)
  | .throw v s => .throw v (linkState w display s)
  | .unknown why s => .unknown why (linkState w display s)
  | .fuel => .fuel
  | .violated promise => .violated promise

def WorldIndependent {α : Type} (w : World) (display : Display) (concrete : M World.probe α)
    (general : M w α) : Prop :=
  ∀ s : State World.probe, general (linkState w display s) = transportResult w display (concrete s)

theorem wi_pure {α : Type} (w : World) (a : α) : WorldIndependent w display (pure a) (pure a) :=
  fun _ => rfl

theorem WorldIndependent.bind {w : World} {α β : Type} {m : M World.probe α} {n : M w α}
    {f : α → M World.probe β} {g : α → M w β} (ha : WorldIndependent w display m n)
    (hf : ∀ a, WorldIndependent w display (f a) (g a)) : WorldIndependent w display (m >>= f) (n >>= g) := by
  intro s
  simp only [M.bind_apply, ha s]
  cases m s with
  | ok a t => exact hf a t
  | _ => rfl

theorem wi_lift {α : Type} (w : World) (a : Except Abort α) :
    WorldIndependent w display (lift a) (lift a) := by
  intro s
  cases a with
  | ok => rfl
  | error reason => cases reason <;> rfl

private theorem wi_region {w : World} {α : Type} {m : M World.probe α} {n : M w α} (id : Nat)
    (h : WorldIndependent w display m n) : WorldIndependent w display (inRegion id m) (inRegion id n) := by
  unfold inRegion
  apply WorldIndependent.bind (fun _ => rfl)
  intro _
  apply h.bind
  intro a
  exact WorldIndependent.bind (fun _ => rfl) fun _ => wi_pure _ a

theorem wi_newCell (w : World) (b : Binding) :
    WorldIndependent w display (newCell b) (newCell b) := by
  intro s
  simp only [newCell, linkState]
  split <;> rfl

private theorem wi_newCells (w : World) (bs : List (Name × Binding)) :
    WorldIndependent w display (newCells bs) (newCells bs) := by
  induction bs with
  | nil => exact wi_pure _ _
  | cons b bs ih =>
    obtain ⟨name, binding⟩ := b
    exact (wi_newCell w binding).bind fun a => ih.bind fun frame => wi_pure w ((name, a) :: frame)

theorem wi_alloc (w : World) (o : Obj) : WorldIndependent w display (alloc o) (alloc o) := by
  intro s
  simp only [alloc, linkState]
  split <;> rfl

theorem wi_initializeObj (w : World) (a : Addr) (f : Obj → Obj) :
    WorldIndependent w display (initializeObj a f) (initializeObj a f) := by
  intro s
  by_cases same : a.region = s.region <;>
    simp only [initializeObj, linkState, same, ↓reduceIte, modifyObj, transportResult]

private theorem wi_addPrototype (w : World) (a : Addr) (kind : FuncKind) :
    WorldIndependent w display (addPrototype a kind) (addPrototype a kind) := by
  unfold addPrototype
  exact (wi_alloc w _).bind fun _ => wi_initializeObj w _ _

private theorem wi_initVar (w : World) (env : Env) (name : Name) (v : Val) :
    WorldIndependent w display (initVar env name v) (initVar env name v) := by
  unfold initVar
  split <;> (intro s; rfl)

theorem wi_selfScope (w : World) (env : Env) (self : Bool) (name : Name) :
    WorldIndependent w display (selfScope env self name) (selfScope env self name) := by
  unfold selfScope
  split
  · unfold declare
    exact (wi_newCells w _).bind fun _ => wi_pure _ _
  · exact wi_pure _ _

theorem wi_initSelf (w : World) (env : Env) (self : Bool) (name : Name) (v : Val) :
    WorldIndependent w display (initSelf env self name v) (initSelf env self name v) := by
  unfold initSelf
  split
  · exact wi_initVar _ _ _ _
  · exact wi_pure _ _

theorem wi_makeFunc (w : World) (env : Env) (f : Func) (name : DisplayName := f.display) :
    WorldIndependent w display (makeFunc env f name) (makeFunc env f name) := by
  unfold makeFunc
  apply (wi_selfScope w env f.self f.name).bind
  intro closed
  apply (wi_alloc w _).bind
  intro a
  have prototype :
    WorldIndependent w display (if f.kind.hasOwnPrototype then addPrototype a f.kind else pure ())
      (if f.kind.hasOwnPrototype then addPrototype a f.kind else pure ()) := by
    split
    · exact wi_addPrototype _ _ _
    · exact wi_pure _ _
  apply prototype.bind
  intro _
  exact (wi_initSelf w closed f.self f.name (.obj a)).bind fun _ => wi_pure _ _

private theorem wi_declare (w : World) (env : Env) (bs : List (Name × Binding)) :
    WorldIndependent w display (declare env bs) (declare env bs) :=
  (wi_newCells w bs).bind fun frame => wi_pure w { env with vars := frame ++ env.vars }

private theorem wi_functions (w : World) (env : Env) (fs : List Func) :
    WorldIndependent w display
      (fs.forM fun f => do initVar env f.name (← makeFunc env f))
      (fs.forM fun f => do initVar env f.name (← makeFunc env f)) := by
  induction fs with
  | nil => exact wi_pure _ _
  | cons f fs ih =>
    exact ((wi_makeFunc w env f).bind fun v => wi_initVar w env f.name v).bind fun _ => ih

/-- Ordinary entry creates parameter cells, lexical bindings and hoisted
closures before the first body statement. None of these steps consults
the host or uses the initial display. -/
theorem wi_enterFactory (w : World) (name : DisplayName) (self : Bool) (params : List Name)
    (body : List Stmt) (site : Option (Nat × Nat)) (closed : Env) (args : List Val) :
    let f := Func.mk name .normal self params body site
    WorldIndependent w display (enterFunction f closed .undef args) (enterFunction f closed .undef args) := by
  dsimp only
  unfold enterFunction
  apply WorldIndependent.bind
  · unfold strictArgumentsBindings
    split
    · exact (wi_alloc w _).bind fun _ => wi_pure w _
    · exact wi_pure w _
  intro supplied
  apply WorldIndependent.bind (wi_pure w (fixedParameterBindings params args))
  intro ps
  apply WorldIndependent.bind (wi_declare w _ _)
  intro env
  unfold enterBlock
  apply WorldIndependent.bind (wi_declare w _ _)
  intro inner
  exact (wi_functions w inner _).bind fun _ => wi_pure w inner

/-- Creating a function in an initializer captures the same cells and
allocates the same self binding and prototype in every initial world. -/
theorem makeFunc_from_probe {s t : State World.probe} {env : Env} {f : Func} {v : Val}
    {name : DisplayName} (made : makeFunc env f name s = .ok v t) (w : World) (d : Display) :
    makeFunc env f name (linkState w d s) = .ok v (linkState w d t) := by
  rw [wi_makeFunc (display := d) w env f name s, made]
  rfl

private theorem wi_makeOpaque (w : World) (code part : Nat) (cells : List (Option Addr))
    (name : DisplayName) (length : Nat) (constructor : Bool) (proto : Addr) :
    WorldIndependent w display (makeOpaque code part cells name length constructor proto)
      (makeOpaque code part cells name length constructor proto) := by
  unfold makeOpaque
  apply (wi_alloc w _).bind
  intro a
  have prototype :
    WorldIndependent w display (if constructor then addPrototype a else pure ())
      (if constructor then addPrototype a else pure ()) := by
    split
    · exact wi_addPrototype _ _ _
    · exact wi_pure _ _
  exact prototype.bind fun _ => wi_pure _ _

private theorem wi_writeVar (w : World) (env : Env) (x : Name) (v : Val) :
    WorldIndependent w display (writeVar env x v) (writeVar env x v) := by
  intro s
  unfold writeVar
  cases found : env.vars.lookup x with
  | none => rfl
  | some a =>
    simp only [M.bind_apply, getState]
    rw [show (linkState w display s).cellAt a = s.cellAt a from rfl]
    cases s.cellAt a with
    | none => rfl
    | some b => obtain ⟨old, mutable⟩ := b; cases old <;> cases mutable <;> rfl

/-- Installing retained functions allocates and initializes cells, but
does not call a function body or inspect the host presentation. -/
theorem wi_initClosures (w : World) (code : Nat) (cells : List (Option Addr)) (env : Env) :
    ∀ decls fns part, WorldIndependent w display (initClosures code cells env decls fns part)
      (initClosures code cells env decls fns part)
  | [], [], _ => wi_pure _ _
  | [], _ :: _, _ | _ :: _, [], _ => fun _ => rfl
  | (x, kind) :: ds, (name, length, ctor) :: fs, part => by
    unfold initClosures
    apply (wi_makeOpaque w code part cells (.fixed name) length ctor functionProto).bind
    intro v
    cases kind <;> first
      | exact (wi_writeVar w env x v).bind fun _ => wi_initClosures w code cells env ds fs (part+1)
      | exact (wi_initVar w env x v).bind fun _ => wi_initClosures w code cells env ds fs (part+1)


private theorem wi_initOpaque (w : World) (code : Nat) (cells : List (Option Addr)) (env : Env)
    (funs : List OpaqueHoist) (part : Nat) :
    WorldIndependent w display (initOpaque code cells env funs part)
      (initOpaque code cells env funs part) := by
  induction funs generalizing part with
  | nil => exact wi_pure _ _
  | cons fn rest ih =>
    obtain ⟨name, length, kind⟩ := fn
    cases kind with
    | ordinary constructor =>
      exact
        (wi_makeOpaque w code part cells (.fixed name) length constructor functionProto).bind fun value =>
          (wi_initVar w env name value).bind fun _ => ih (part + 1)
    | asyncFn =>
      exact
        (wi_makeOpaque w code part cells (.fixed name) length false asyncFunctionProto).bind fun value =>
          (wi_initVar w env name value).bind fun _ => ih (part + 1)
    | generator async =>
      have make : WorldIndependent w display (makeOpaqueGenerator code part cells (.fixed name) length async)
          (makeOpaqueGenerator code part cells (.fixed name) length async) := by
        unfold makeOpaqueGenerator
        exact (wi_alloc w _).bind fun a =>
          (wi_addPrototype w a _).bind fun _ => wi_pure _ _
      exact make.bind fun value => (wi_initVar w env name value).bind fun _ => ih (part + 1)

private theorem wi_initFunctions (w : World) (units : List LinkedUnit) :
    WorldIndependent w display (initFunctions units) (initFunctions units) := by
  induction units with
  | nil => exact wi_pure _ _
  | cons u us
    ih =>
    have fn : WorldIndependent w display (initFunction u) (initFunction u) := by
      obtain ⟨id, stmt, env⟩ := u
      cases stmt <;> try exact wi_pure _ _
      case funDecl f =>
        exact wi_region id ((wi_makeFunc w env f).bind fun v => wi_initVar w env f.name v)
      case «opaque» code decls funs free run =>
        cases funs with
        | nil => exact wi_pure _ _
        | cons hoist rest =>
          exact wi_region id
            (wi_initOpaque w code (opaqueCells env decls (hoist :: rest) free) env (hoist :: rest) 1)
    exact fn.bind fun _ => ih

private theorem wi_declareTops (w : World) (units : List (Nat × Stmt)) :
    WorldIndependent w display (declareTops units) (declareTops units) := by
  induction units with
  | nil => exact wi_pure _ _
  | cons u us ih =>
    obtain ⟨id, stmt⟩ := u
    exact
      (wi_region id (wi_newCells w stmt.bindings)).bind fun frame =>
        ih.bind fun frames => wi_pure w ((id, frame) :: frames)

private theorem wi_link (w : World) (p : Program) : WorldIndependent w display (link p) (link p) := by
  unfold link linkUsingScopes
  have ids : WorldIndependent w display (checkIdentities p.tops) (checkIdentities p.tops) := by
    unfold checkIdentities
    split <;> (intro s; rfl)
  exact
    ids.bind fun _ =>
      (wi_declareTops w p.tops).bind fun frames =>
        (wi_lift w (p.scopes frames p.loaded)).bind fun linked =>
          (wi_initFunctions w ((unitsOf linked).mergeSort fun a b => decide (a.1 ≤ b.1))).bind
            fun _ => wi_pure w linked

/-- A computed successful link in the probe world describes the scopes and
initial CoreJS state in every world. -/
theorem link_from_probe {p : Program} (concrete : CheckedLink p World.probe []) (w : World)
    (display : Display) :
    link p (initialState w p.regions display) = .ok concrete.linked (linkState w display concrete.ready) := by
  change link p (linkState w display (initialState World.probe p.regions [])) = _
  rw [wi_link w p _, concrete.equation]
  rfl

def CheckedLink.forWorld {p : Program} (checked : CheckedLink p World.probe []) (w : World)
    (display : Display) : CheckedLink p w display :=
  ⟨checked.linked, linkState w display checked.ready, link_from_probe checked w display⟩

/-- Ordered declarations from one statement, without any allocated cells. -/
structure CachedBindings where
  stmt : Stmt
  bindings : List (Name × Binding)
  exact : bindings = stmt.bindings

abbrev BindingCache := Std.HashMap Nat CachedBindings

def BindingCache.ofProgram (p : Program) : BindingCache :=
  p.modules.foldl (fun cache m => m.body.foldl (fun cache (id, stmt) =>
    cache.insert id ⟨stmt, stmt.bindings, rfl⟩) cache) {}

def CachedBindings.forStmt (entry : CachedBindings) (stmt : Stmt) :
    {bindings : List (Name × Binding) // bindings = stmt.bindings} :=
  -- Moves share the original statement objects. Even when an ID is reused for
  -- different syntax, this shortcut can return only the actual bindings.
  if same : withPtrEq entry.stmt stmt
      (fun _ => decide (entry.bindings = stmt.bindings))
      (fun h => by simp [entry.exact, h]) then
    ⟨entry.bindings, of_decide_eq_true (by simpa only [withPtrEq] using same)⟩
  else
    ⟨stmt.bindings, rfl⟩

def BindingCache.lookupBindings (cache : BindingCache) (id : Nat) (stmt : Stmt) :
    {bindings : List (Name × Binding) // bindings = stmt.bindings} :=
  match cache[id]? with
  | some entry => entry.forStmt stmt
  | none => ⟨stmt.bindings, rfl⟩

def declareTopsCached {W : World} (cache : BindingCache) :
    List (Nat × Stmt) → M W (List (Nat × List (Name × Addr)))
  | [] => pure []
  | (id, stmt) :: rest => do
    let frame ← inRegion id (newCells (cache.lookupBindings id stmt).val)
    let frames ← declareTopsCached cache rest
    pure ((id, frame) :: frames)

private theorem declareTopsCached_eq {W : World} (cache : BindingCache) (tops : List (Nat × Stmt)) :
    declareTopsCached (W := W) cache tops = declareTops tops := by
  induction tops with
  | nil => rfl
  | cons top rest ih =>
    rcases top with ⟨id, stmt⟩
    simp only [declareTopsCached, declareTops, (cache.lookupBindings id stmt).property, ih]

def checkLinkUsing (p : Program) (run : M World.probe (List (Module × Env)))
    (same : run = link p) : Except String (CheckedLink p World.probe []) :=
  match h : run (initialState World.probe p.regions []) with
  | .ok linked ready => .ok ⟨linked, ready, by rw [← same]; exact h⟩
  | .unknown reason _ => .error reason.message
  | .throw _ _ => .error "the module graph threw during linking"
  | .fuel => .error "linking exhausted fuel"
  | .violated promise => .error s!"linking violated the promise {promise}"

def checkLink (p : Program) : Except String (CheckedLink p World.probe []) :=
  checkLinkUsing p (link p) rfl

/-- Link the actual candidate, reusing only the syntax-derived declarations.
Cell allocation, import resolution and hoisted captures still use its layout. -/
def checkLinkCached (p : Program) (cache : BindingCache) : Except String (CheckedLink p World.probe []) :=
  checkLinkUsing p
    (linkUsingScopes p (fun frames => lift (p.scopes frames p.loaded)) (declareTopsCached cache)) (by
      have h : declareTopsCached (W := World.probe) cache = declareTops :=
        funext (declareTopsCached_eq cache)
      simp only [h, link])

/-- Checked links for two programs in the same probe world. -/
structure CheckedProbePair (source candidate : Program) where
  before : CheckedLink source World.probe []
  after : CheckedLink candidate World.probe []

def checkProbePair (source candidate : Program) :
    Except String (CheckedProbePair source candidate) := do
  let before ← (checkLink source).mapError ("original linker: " ++ ·)
  let after ← (checkLink candidate).mapError ("candidate linker: " ++ ·)
  return ⟨before, after⟩

theorem CheckedProbePair.sameExports {source candidate : Program}
    (pair : CheckedProbePair source candidate)
    (exportsMatched : exportsMatchFrom pair.before pair.after = true) :
    SameExports source candidate := by
  apply sameExports_of_match
  intro w
  rw [exportsMatch_from_checked (pair.before.forWorld w []) (pair.after.forWorld w [])]
  exact exportsMatched

end CoreJS.LinkedBehavior

end
