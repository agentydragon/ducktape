module

public import EsmSplit.CoreJS.Runtime.FunctionOps
public import EsmSplit.ModuleOrder
public import Std.Data.HashMap.Lemmas

@[expose] public section

namespace CoreJS

variable {W : World}

/-! ## Programs

**Regions.** The statement with identity `i` owns region `i + 1`: its bindings and, for a function declaration, its
function are made there when the program is linked, and what it allocates when it runs goes there too. Region 0 holds
the host's objects. So where a statement allocates depends on its identity and on nothing else: not on its module, and
not on what ran before it.

**Linking** makes every binding of every loaded module, then the scope of each module, then the declared functions,
before any statement runs. It visits the statements of all modules in the order of their identities. No program code
runs while a program is linked, so the order cannot be observed; this one does not depend on how the statements are
divided into modules.

**Evaluation** follows the specification for modules without a top-level `await`: depth-first over the `import`s in
source order, a module after the modules it imports, a module that was entered already skipped (that is how a cycle
ends). The order does not depend on what the modules do, so it is computed first (`Program.evalOrder`).

**Cycles.** This is ECMA-262's InnerModuleLinking and InnerModuleEvaluation on a cyclic graph too. Every binding exists
and every function declaration has its value before any module of a cycle runs; an import names the exporter's cell
itself, so it reads whatever that cell holds when it runs. `let`, `const` and `class` bindings stay uninitialized
until their statement runs, and reading one earlier throws. The specification's strongly connected component
bookkeeping (`[[DFSAncestorIndex]]`, `[[CycleRoot]]`) only records which modules share an error or wait for an
asynchronous one. A throw ends the run here, and the frontends refuse a top-level `await`.
-/

/-- `display`: the presentation, how binding-derived names read. -/
def initialState (W : World) (regions : Nat) (display : Display) : State W where
  heap := #[builtins] ++ Array.replicate regions #[]
  cells := Array.replicate (regions + 1) #[]
  region := 0
  out := #[]
  world := { state := W.init, handed := #[] }
  display

def Program.find (P : Program) (name : String) : Option Module :=
  P.modules.find? (·.name == name)

def Program.visit (P : Program) :
    Nat → String → List String × List String → List String × List String :=
  EsmSplit.visitImports fun m => ((P.find m).map fun md => md.imports.map (·.source)).getD []

/-- The order in which the modules run. -/
def Program.evalOrder (P : Program) : List String :=
  (P.visit (P.modules.length + 1) P.entry ([], [])).2

/-- The modules the entry reaches, in the order they run. -/
def Program.loaded (P : Program) : List Module :=
  P.evalOrder.filterMap P.find

/-- The top-level statements of the loaded modules, each with its identity, in the order of the identities. -/
def Program.tops (P : Program) : List (Nat × Stmt) :=
  (P.loaded.flatMap (·.body)).mergeSort fun a b => decide (a.1 ≤ b.1)

/-- One more than the largest identity: the regions a run needs besides region 0. -/
def Program.regions (P : Program) : Nat :=
  (P.modules.flatMap fun m => m.body.map (·.1 + 1)).foldl max 0

/-- Run `m` in the region of the statement with identity `id`. A run that does not end well stays there. -/
def inRegion {α : Type} (id : Nat) (m : M W α) : M W α := do
  modifyState fun s => { s with region := id + 1 }
  let a ← m
  modifyState fun s => { s with region := 0 }
  pure a

theorem inRegion_result {α : Type} (id : Nat) (m : M W α) (s : State W) :
    inRegion id m s =
      match m { s with region := id + 1 } with
      | .ok a t => .ok a { t with region := 0 }
      | .throw v t => .throw v t
      | .unknown why t => .unknown why t
      | .fuel => .fuel
      | .violated promise => .violated promise := by
  simp only [inRegion, M.bind_apply, modifyState]
  cases m { s with region := id + 1 } <;> rfl

theorem inRegion_ok_state {α : Type} {id : Nat} {m : M W α} {s s' : State W} {f : α}
    (h : inRegion id m s = .ok f s') :
    ∃ u, m { s with region := id + 1 } = .ok f u ∧ s' = { u with region := 0 } := by
  rw [inRegion_result] at h
  cases step : m { s with region := id + 1 } with
  | ok a t =>
    rw [step] at h
    cases h
    exact ⟨t, rfl, rfl⟩
  | _ => rw [step] at h; contradiction

/-- The bindings a top-level statement declares: its `var` names start as `undefined`, the others uninitialized. -/
def Stmt.bindings (s : Stmt) : List (Name × Binding) :=
  match s with
  | .opaque _ decls funs _ _ =>
    (decls.map fun (x, kind) =>
        (x, { value := if kind == .var then some .undef else none, mutable := kind != .const })) ++
      funs.map fun (x, _) => (x, { value := none, mutable := true })
  | s =>
    ((varNamesOf [s]).eraseDups.map fun x => (x, { value := some .undef, mutable := true })) ++
      (lexDecls [s]).map fun (x, mutable) => (x, { value := none, mutable })

/-- The bindings of each statement, made in its region: its identity with its names and where they are. -/
def declareTops : List (Nat × Stmt) → M W (List (Nat × List (Name × Addr)))
  | [] => pure []
  | (id, s) :: rest => do
    let frame ← inRegion id (newCells s.bindings)
    let frames ← declareTops rest
    pure ((id, frame) :: frames)

/-- The names a module declares itself, given the bindings of every statement. A name that two statements declare
(`var`) means the first one's binding. -/
def Module.scope (frames : List (Nat × List (Name × Addr))) (m : Module) : List (Name × Addr) :=
  m.body.flatMap fun (id, _) => (frames.lookup id).getD []

/-- Index the first frame for each ID, as in List.lookup (including on duplicate IDs). -/
def frameIndex (frames : List (Nat × List (Name × Addr))) :=
  frames.foldr (fun (id, frame) (m : Std.HashMap Nat (List (Name × Addr))) => m.insert id frame) {}

private theorem frameIndex_lookup (frames : List (Nat × List (Name × Addr))) (id : Nat) :
    (frameIndex frames)[id]? = frames.lookup id := by
  induction frames with
  | nil => simp [frameIndex]
  | cons p rest ih =>
    obtain ⟨key, frame⟩ := p
    change
      ((frameIndex rest).insert key frame)[id]? =
        (match id == key with
        | true => some frame
        | false => rest.lookup id)
    rw [Std.HashMap.getElem?_insert]
    by_cases h : key = id
    · subst id; simp
    · rw [beq_eq_false_iff_ne.mpr h, beq_eq_false_iff_ne.mpr (Ne.symm h)]
      exact ih

def Module.indexedScope (frames : List (Nat × List (Name × Addr))) (m : Module) :
    List (Name × Addr) :=
  let index := frameIndex frames
  m.body.flatMap fun (id, _) => (index[id]?).getD []

@[csimp]
theorem Module.scope_eq_indexedScope : @Module.scope = @Module.indexedScope := by
  funext frames m
  simp only [Module.scope, Module.indexedScope, frameIndex_lookup]

/-- Follow local export aliases through imports until the declaring module supplies
the live cell. The specification and compiled linker differ only in scope lookup. -/
def Program.resolveImportCellWith (P : Program) (scope : Module → List (Name × Addr)) :
    Nat → String → Name → Except Abort Addr
  | 0, _, _ => .error (.error .syntax "cyclic re-export of an imported binding")
  | fuel + 1, source, name => do
    let some m :=
      P.find source | throw (.unknown "model: an import of a module that is not in the program")
    let some x :=
      m.exports.lookup name | throw (.error .syntax s!"the module {source} does not export {name}")
    if let some a := (scope m).lookup x then
      return a
    let request :=
      m.imports.findSome? fun i =>
        (i.names.find? (fun (_, localName) => localName == x)).map fun (publicName, _) =>
          (i.source, publicName)
    let some (provider, publicName) :=
      request | throw (.error .syntax s!"the export {name} of {source} is unbound")
    P.resolveImportCellWith scope fuel provider publicName

def Program.resolveImportCell (P : Program) (frames : List (Nat × List (Name × Addr))) :
    Nat → String → Name → Except Abort Addr :=
  P.resolveImportCellWith (Module.scope frames)

/-- Named imports and local export lists alias the original declaration's cell. A resolution
can visit each (module, public name) at most once before repeating the same request forever.
The number of export entries bounds those visits, with one extra step to report a missing
export or module after the last entry. -/
def Program.importCell (P : Program) (frames : List (Nat × List (Name × Addr))) (source : String)
    (name : Name) : Except Abort Addr :=
  P.resolveImportCell frames ((P.modules.map (·.exports.length)).sum + 1) source name

theorem Program.importCell_local {P : Program} {frames : List (Nat × List (Name × Addr))}
    {source : String} {name x : Name} {m : Module} {a : Addr} (hmod : P.find source = some m)
    (hexp : m.exports.lookup name = some x) (hcell : (m.scope frames).lookup x = some a) :
    P.importCell frames source name = .ok a := by
  simp only [Program.importCell, Program.resolveImportCell, Program.resolveImportCellWith, hmod, hexp, hcell]
  rfl

def Program.importCells (P : Program) (frames : List (Nat × List (Name × Addr))) (source : String) :
    List (Name × Name) → Except Abort (List (Name × Addr))
  | [] => pure []
  | (name, x) :: rest => do
    let a ← P.importCell frames source name
    pure ((x, a) :: (← P.importCells frames source rest))

/-- The bindings a module's `import`s give it, under their local names. -/
def Program.imported (P : Program) (frames : List (Nat × List (Name × Addr))) :
    List Import → Except Abort (List (Name × Addr))
  | [] => pure []
  | i :: rest => do
    let cells ←
      if (P.find i.source).isSome then
        P.importCells frames i.source i.names
      else
        .error (.unknown "model: an import of a module that is not in the program")
    pure (cells ++ (← P.imported frames rest))

/-- The scope of each module: what it declares and what it imports. `this` is `undefined` in a module. -/
def Program.scopes (P : Program) (frames : List (Nat × List (Name × Addr))) :
    List Module → Except Abort (List (Module × Env))
  | [] => pure []
  | m :: rest => do
    let imported ← P.imported frames m.imports
    pure ((m, { vars := m.scope frames ++ imported, this := .undef }) :: (← P.scopes frames rest))

/-- Index the first entry for each name, including repeated declarations. -/
def bindingMap {α : Type} (vars : List (Name × α)) : Std.HashMap Name α :=
  vars.foldr (fun b m => m.insert b.1 b.2) {}

theorem bindingMap_lookup {α : Type} (vars : List (Name × α)) (x : Name) :
    (bindingMap vars)[x]? = vars.lookup x := by
  induction vars with
  | nil => simp [bindingMap]
  | cons b rest ih =>
    simp only [bindingMap, List.foldr_cons] at ih ⊢
    rw [Std.HashMap.getElem?_insert, ih]
    by_cases h : x = b.1
    · subst h; simp [List.lookup]
    · have : (x == b.fst) = false := beq_false_of_ne h
      simp [List.lookup, this, Ne.symm h]

/-! The compiled linker indexes the frames, the modules and the names of each module once per link. Otherwise each
import would search the module list and build the whole scope of its provider. -/

def Module.scopeIn (index : Std.HashMap Nat (List (Name × Addr))) (m : Module) :
    List (Name × Addr) :=
  m.body.flatMap fun (id, _) => (index[id]?).getD []

private theorem Module.scope_eq_scopeIn (frames : List (Nat × List (Name × Addr))) (m : Module) :
    m.scope frames = m.scopeIn (frameIndex frames) := by
  simp only [Module.scope, Module.scopeIn, frameIndex_lookup]

/-- What resolving an import asks of a module. -/
structure Provider where
  exports : Name → Option Name
  cell : Name → Option Addr
  imports : List Import

def Provider.ofScope (scope : Module → List (Name × Addr)) (m : Module) : Provider :=
  ⟨(m.exports.lookup ·), ((scope m).lookup ·), m.imports⟩

/-- `Provider.ofScope` with an index for each list. -/
def Provider.indexed (index : Std.HashMap Nat (List (Name × Addr))) (m : Module) : Provider :=
  let exports := bindingMap m.exports
  let cells := bindingMap (m.scopeIn index)
  ⟨(exports[·]?), (cells[·]?), m.imports⟩

private theorem Provider.indexed_eq (frames : List (Nat × List (Name × Addr))) :
    Provider.indexed (frameIndex frames) = Provider.ofScope (Module.scope frames) := by
  funext m
  simp only [Provider.indexed, Provider.ofScope, bindingMap_lookup, Module.scope_eq_scopeIn]

abbrev Providers := Std.HashMap String Provider

def Program.providers (P : Program) (index : Std.HashMap Nat (List (Name × Addr))) : Providers :=
  bindingMap (P.modules.map fun m => (m.name, Provider.indexed index m))

private theorem Program.providers_find (P : Program) (frames : List (Nat × List (Name × Addr))) (name : String) :
    (P.providers (frameIndex frames))[name]? = (P.find name).map (Provider.ofScope (Module.scope frames)) := by
  simp only [Program.providers, bindingMap_lookup, Provider.indexed_eq, Program.find]
  induction P.modules with
  | nil => rfl
  | cons m rest ih =>
    simp only [List.map_cons, List.lookup_cons, List.find?_cons, ih]
    rw [Bool.beq_comm (a := name)]
    cases m.name == name <;> rfl

def Providers.resolve (table : Providers) : Nat → String → Name → Except Abort Addr
  | 0, _, _ => .error (.error .syntax "cyclic re-export of an imported binding")
  | fuel + 1, source, name => do
    let some m := table[source]? | throw (.unknown "model: an import of a module that is not in the program")
    let some x := m.exports name | throw (.error .syntax s!"the module {source} does not export {name}")
    if let some a := m.cell x then
      return a
    let request :=
      m.imports.findSome? fun i =>
        (i.names.find? (fun (_, localName) => localName == x)).map fun (publicName, _) =>
          (i.source, publicName)
    let some (provider, publicName) :=
      request | throw (.error .syntax s!"the export {name} of {source} is unbound")
    table.resolve fuel provider publicName

private theorem Program.resolveImportCell_eq (P : Program) (frames : List (Nat × List (Name × Addr))) (fuel : Nat)
    (source : String) (name : Name) :
    P.resolveImportCell frames fuel source name = (P.providers (frameIndex frames)).resolve fuel source name := by
  unfold Program.resolveImportCell
  induction fuel generalizing source name with
  | zero => rfl
  | succ fuel ih =>
    simp only [Program.resolveImportCellWith, Providers.resolve, P.providers_find]
    cases P.find source with
    | none => rfl
    | some m => simp only [Option.map_some, Provider.ofScope, ih]

def Providers.importCells (table : Providers) (fuel : Nat) (source : String) :
    List (Name × Name) → Except Abort (List (Name × Addr))
  | [] => pure []
  | (name, x) :: rest => do
    let a ← table.resolve fuel source name
    pure ((x, a) :: (← table.importCells fuel source rest))

def Providers.imported (table : Providers) (fuel : Nat) : List Import → Except Abort (List (Name × Addr))
  | [] => pure []
  | i :: rest => do
    let cells ←
      if table[i.source]?.isSome then
        table.importCells fuel i.source i.names
      else
        .error (.unknown "model: an import of a module that is not in the program")
    pure (cells ++ (← table.imported fuel rest))

def Providers.scopes (table : Providers) (index : Std.HashMap Nat (List (Name × Addr))) (fuel : Nat) :
    List Module → Except Abort (List (Module × Env))
  | [] => pure []
  | m :: rest => do
    let imported ← table.imported fuel m.imports
    pure ((m, { vars := m.scopeIn index ++ imported, this := .undef }) :: (← table.scopes index fuel rest))

/-- `Program.scopes` with the indices and the `importCell` fuel computed once. -/
def Program.indexedScopes (P : Program) (frames : List (Nat × List (Name × Addr))) (ms : List Module) :
    Except Abort (List (Module × Env)) :=
  let index := frameIndex frames
  (P.providers index).scopes index ((P.modules.map (·.exports.length)).sum + 1) ms

private theorem Program.importCells_eq (P : Program) (frames : List (Nat × List (Name × Addr)))
    (source : String) :
    ∀ names, P.importCells frames source names =
      (P.providers (frameIndex frames)).importCells ((P.modules.map (·.exports.length)).sum + 1) source names
  | [] => rfl
  | (name, x) :: rest => by
    simp only [Program.importCells, Providers.importCells, Program.importCell,
      Program.resolveImportCell_eq, Program.importCells_eq P frames source rest]

private theorem Program.imported_eq (P : Program) (frames : List (Nat × List (Name × Addr))) :
    ∀ imports, P.imported frames imports =
      (P.providers (frameIndex frames)).imported ((P.modules.map (·.exports.length)).sum + 1) imports
  | [] => rfl
  | i :: rest => by
    simp only [Program.imported, Providers.imported, Program.importCells_eq, P.providers_find,
      Option.isSome_map, Program.imported_eq P frames rest]

private theorem Program.scopes_eq_in (P : Program) (frames : List (Nat × List (Name × Addr))) :
    ∀ ms, P.scopes frames ms = P.indexedScopes frames ms
  | [] => rfl
  | m :: rest => by
    simp only [Program.scopes, Program.indexedScopes, Providers.scopes, Program.imported_eq,
      Module.scope_eq_scopeIn, Program.scopes_eq_in P frames rest]

@[csimp]
theorem Program.scopes_eq_indexedScopes : @Program.scopes = @Program.indexedScopes := by
  funext P frames ms
  exact P.scopes_eq_in frames ms

/-- A top-level statement paired with its original identity and linked module scope. -/
abbrev LinkedUnit :=
  Nat × Stmt × Env

abbrev LinkedUnit.id (u : LinkedUnit) : Nat :=
  u.1

abbrev LinkedUnit.stmt (u : LinkedUnit) : Stmt :=
  u.2.1

abbrev LinkedUnit.env (u : LinkedUnit) : Env :=
  u.2.2

/-- The statements of linked modules, each with its identity and the scope of its module, in the order they run:
module after module, and the statements of a module in order. -/
def unitsOf (linked : List (Module × Env)) : List LinkedUnit :=
  linked.flatMap fun (m, env) => m.body.map fun (id, s) => (id, s, env)

/-- `List.lookup` on a scope's bindings through a hash map. Every unit of a
module has the module's scope, often tens of thousands of bindings. -/
structure ScopeIndex where
  vars : List (Name × Addr)
  map : Std.HashMap Name Addr
  exact : ∀ x, map[x]? = vars.lookup x

/-- Reuse the previous unit's index for the same bindings, which consecutive
units of one module share as one object, so the comparison is by pointer. -/
def ScopeIndex.of (vars : List (Name × Addr)) :
    Option ScopeIndex → {i : ScopeIndex // i.vars = vars}
  | some i =>
    match withPtrEqDecEq withPtrEq (fun _ _ _ _ => rfl) i.vars vars (fun _ => inferInstance) with
    | isTrue h => ⟨{ i with vars, exact := h ▸ i.exact }, rfl⟩
    | isFalse _ => ⟨⟨vars, bindingMap vars, bindingMap_lookup vars⟩, rfl⟩
  | none => ⟨⟨vars, bindingMap vars, bindingMap_lookup vars⟩, rfl⟩

/-- `initVar` at a binding already looked up. -/
def initAt (a : Option Addr) (v : Val) : M W Unit :=
  match a with
  | some a => setCell a v
  | none => unknown "model: a declaration outside its scope"

theorem initVar_eq (env : Env) (x : Name) (v : Val) :
    initVar (W := W) env x v = initAt (env.vars.lookup x) v :=
  rfl

/-- The functions an opaque statement declares get their values: function `k` is part `k` of its code. -/
def initOpaqueWith (code : Nat) (cells : List (Option Addr)) (setBinding : Name → Val → M W Unit) :
    List OpaqueHoist → Nat → M W Unit
  | [], _ => pure ()
  | (x, length, kind) :: rest, part => do
    let v ←
      match kind with
      | .ordinary constructor =>
        makeOpaque code part cells (.fixed x) length constructor
      | .asyncFn =>
        makeOpaque code part cells (.fixed x) length false asyncFunctionProto
      | .generator async =>
        makeOpaqueGenerator code part cells (.fixed x) length async
    setBinding x v
    initOpaqueWith code cells setBinding rest (part + 1)

def initOpaque (code : Nat) (cells : List (Option Addr)) (env : Env) :
    List OpaqueHoist → Nat → M W Unit :=
  initOpaqueWith code cells (initVar env)

/-- A declared function gets its value, in the region of its declaration and the scope of its module. -/
def initFunction : LinkedUnit → M W Unit
  | (id, .funDecl f, env) =>
    inRegion id
      (do
        initVar env f.name (← makeFunc env f))
  | (_, .opaque _ _ [] _ _, _) => pure ()
  | (id, .opaque code decls funs free _, env) =>
    inRegion id (initOpaque code (opaqueCells env decls funs free) env funs 1)
  | _ => pure ()

/-- Share one name index between capture lookup and function initialization for an opaque provider. -/
def initFunctionIndexed : LinkedUnit → M W Unit
  | (id, .funDecl f, env) =>
    inRegion id (do initVar env f.name (← makeFunc env f))
  | (_, .opaque _ _ [] _ _, _) => pure ()
  | (id, .opaque code decls funs free _, env) =>
    let index := bindingMap env.vars
    let cells := (opaqueNames decls funs free).map fun x => index[x]?
    let setBinding (x : Name) (v : Val) :=
      match index[x]? with
      | some a => setCell a v
      | none => unknown "model: a declaration outside its scope"
    inRegion id (initOpaqueWith code cells setBinding funs 1)
  | _ => pure ()

@[csimp]
theorem initFunction_eq_indexed : @initFunction = @initFunctionIndexed := by
  funext W u
  obtain ⟨id, stmt, env⟩ := u
  cases stmt <;> try rfl
  rename_i code decls funs free _
  cases funs with
  | nil => rfl
  | cons f rest =>
    simp only [initFunction, initFunctionIndexed, initOpaque, opaqueCells, bindingMap_lookup]
    rfl

def initFunctions : List LinkedUnit → M W Unit
  | [] => pure ()
  | u :: rest => do
    initFunction u
    initFunctions rest

/-- `Env.capture` with the scope's bindings looked up through `index`. -/
def ScopeIndex.capture (index : ScopeIndex) (env : Env) (names : List Name) : Env where
  vars := names.eraseDups.filterMap fun x => (index.map[x]?).map (x, ·)
  this := env.this
  home := env.home

theorem ScopeIndex.capture_eq {index : ScopeIndex} {env : Env} (h : index.vars = env.vars)
    (names : List Name) : index.capture env names = env.capture names := by
  simp only [ScopeIndex.capture, Env.capture, index.exact, h]

/-- `makeFunc` with the scope's bindings looked up through `index`. A function
with a self binding declares a new frame first, so it takes `makeFunc`. -/
def makeFuncIndexed (index : ScopeIndex) (env : Env) (f : Func) : M W Val :=
  if f.self then makeFunc env f else do
  let closed := index.capture env f.closes
  let closed := if f.kind == .normal then { closed with home := none } else closed
  let a ←
    alloc
        { proto := some f.intrinsicProto, code := some (.closure f closed []),
          props :=
            [("length", .data (.num (Float.ofNat f.length)) false false true),
              ("name", f.display.property)] }
  (if f.kind.hasOwnPrototype then addPrototype a f.kind else pure ())
  (pure () : M W Unit)
  pure (.obj a)

theorem makeFuncIndexed_eq {index : ScopeIndex} {env : Env} (h : index.vars = env.vars) (f : Func) :
    makeFuncIndexed (W := W) index env f = makeFunc env f := by
  unfold makeFuncIndexed
  split
  · rfl
  · rename_i self
    rw [index.capture_eq h]
    simp only [makeFunc, selfScope, initSelf, self, Bool.false_eq_true, ↓reduceIte]
    rfl

/-- `initFunction` with the unit's scope looked up through `index`. -/
def initFunctionIndexedBy (index : ScopeIndex) : LinkedUnit → M W Unit
  | (id, .funDecl f, env) =>
    inRegion id (do initAt (index.map[f.name]?) (← makeFuncIndexed index env f))
  | (_, .opaque _ _ [] _ _, _) => pure ()
  | (id, .opaque code decls funs free _, _) =>
    inRegion id (initOpaqueWith code ((opaqueNames decls funs free).map fun x => index.map[x]?)
      (fun x v => initAt (index.map[x]?) v) funs 1)
  | _ => pure ()

theorem initFunctionIndexedBy_eq {index : ScopeIndex} {u : LinkedUnit} (h : index.vars = u.env.vars) :
    initFunctionIndexedBy (W := W) index u = initFunction u := by
  obtain ⟨id, stmt, env⟩ := u
  simp only [LinkedUnit.env] at h
  cases stmt <;> try rfl
  · rename_i f
    simp only [initFunctionIndexedBy, initFunction, makeFuncIndexed_eq h, index.exact, h, initVar_eq]
  · rename_i code decls funs free _
    cases funs with
    | nil => rfl
    | cons f rest =>
      have setBinding : (fun x v => initAt (W := W) (env.vars.lookup x) v) = initVar env := rfl
      simp only [initFunctionIndexedBy, initFunction, initOpaque, opaqueCells, index.exact, h,
        setBinding]

/-- Whether the modeled linker leaves this statement for execution without
installing any function value at link time. -/
def Stmt.unhoisted : Stmt → Bool
  | .funDecl _ => false
  | .opaque _ _ funs _ _ => funs.isEmpty
  | _ => true

theorem initFunction_unhoisted {u : LinkedUnit} (h : u.stmt.unhoisted = true) :
    initFunction (W := W) u = pure () := by
  obtain ⟨id, stmt, env⟩ := u
  change stmt.unhoisted = true at h
  cases stmt with
  | «opaque» _ _ funs _ _ => cases funs <;> simp_all [Stmt.unhoisted, initFunction]
  | _ => simp_all [Stmt.unhoisted, initFunction]

/-- Hoisting visits statement identities in order, so it can alternate
between modules. A module's own bindings precede its imports, making
the first address a cheap key for finding a previous index. The key
is only a hint. `ScopeIndex.of` checks the entire ordered scope before
reuse, even for arbitrary linked units that share the first address. -/
def initFunctionsIndexed (us : List LinkedUnit) : M W Unit :=
  go {} us
where
  go (scopes : Std.HashMap (Option Addr) ScopeIndex) : List LinkedUnit → M W Unit
    | [] => pure ()
    | u :: rest =>
      if u.stmt.unhoisted then go scopes rest
      else do
        let key := u.env.vars.head?.map Prod.snd
        let ⟨index, _⟩ := ScopeIndex.of u.env.vars scopes[key]?
        initFunctionIndexedBy index u
        go (scopes.insert key index) rest

private theorem initFunctionsIndexed_go (scopes : Std.HashMap (Option Addr) ScopeIndex) :
    ∀ us : List LinkedUnit, initFunctionsIndexed.go (W := W) scopes us = initFunctions us
  | [] => rfl
  | u :: rest => by
    cases h : u.stmt.unhoisted with
    | true => simp [initFunctionsIndexed.go, h, initFunctions, initFunction_unhoisted h, initFunctionsIndexed_go]
    | false =>
      let key := u.env.vars.head?.map Prod.snd
      simp [initFunctionsIndexed.go, h, initFunctions, key,
        initFunctionIndexedBy_eq (ScopeIndex.of u.env.vars scopes[key]?).2, initFunctionsIndexed_go]

@[csimp] theorem initFunctions_eq_indexed : @initFunctions = @initFunctionsIndexed := by
  funext W us
  exact (initFunctionsIndexed_go {} us).symm

def strictlyAscending : List Nat → Bool
  | a :: b :: rest => a < b && strictlyAscending (b :: rest)
  | _ => true

private theorem pairwise_of_strictlyAscending :
    ∀ {l : List Nat}, strictlyAscending l = true → l.Pairwise (· < ·)
  | [], _ | [_], _ => by simp
  | a :: b :: rest, h => by
    simp only [strictlyAscending, Bool.and_eq_true, decide_eq_true_eq] at h
    have tail := pairwise_of_strictlyAscending h.2
    refine List.pairwise_cons.mpr ⟨fun c mem => ?_, tail⟩
    rcases List.mem_cons.mp mem with rfl | mem
    · exact h.1
    · exact Nat.lt_trans h.1 (List.rel_of_pairwise_cons tail mem)

private theorem strictlyAscending_of_pairwise :
    ∀ {l : List Nat}, l.Pairwise (fun a b => decide (a ≤ b) = true) → l.Nodup →
      strictlyAscending l = true
  | [], _, _ | [_], _, _ => by simp [strictlyAscending]
  | a :: b :: rest, sorted, nodup => by
    have le : a ≤ b := by simpa using List.rel_of_pairwise_cons sorted List.mem_cons_self
    have ne : a ≠ b := List.rel_of_pairwise_cons nodup List.mem_cons_self
    simp only [strictlyAscending, Bool.and_eq_true, decide_eq_true_eq]
    exact ⟨Nat.lt_of_le_of_ne le ne,
      strictlyAscending_of_pairwise sorted.of_cons (List.nodup_cons.mp nodup).2⟩

/-- `List.Nodup` in O(n log n): sort, then compare neighbours. Statement
identities span a whole graph, where the quadratic default dominates linking. -/
def nodupDecidable (l : List Nat) : Decidable l.Nodup :=
  decidable_of_iff (strictlyAscending (l.mergeSort fun a b => decide (a ≤ b)) = true) <| by
    have perm := List.mergeSort_perm l fun a b => decide (a ≤ b)
    constructor
    · intro h
      exact perm.nodup_iff.mp ((pairwise_of_strictlyAscending h).imp Nat.ne_of_lt)
    · intro h
      exact strictlyAscending_of_pairwise
        (List.pairwise_mergeSort (fun _ _ _ ab bc => by simp at ab bc ⊢; omega)
          (fun a b => by simp; omega) l)
        (perm.nodup_iff.mpr h)

/-- Is every identity in use once? The bindings of a statement are looked up by it. -/
def checkIdentities (tops : List (Nat × Stmt)) : M W Unit :=
  haveI := nodupDecidable (tops.map (·.1))
  if (tops.map (·.1)).Nodup then pure () else unknown "model: two statements have one identity"

/-- Install scopes after declarations have cells but before hoisted functions capture them. -/
def linkUsingScopes (P : Program)
    (scopes : List (Nat × List (Name × Addr)) → M W (List (Module × Env)))
    (declare : List (Nat × Stmt) → M W (List (Nat × List (Name × Addr))) := declareTops) :
    M W (List (Module × Env)) := do
  let tops := P.tops
  checkIdentities tops
  let frames ← declare tops
  let linked ← scopes frames
  initFunctions ((unitsOf linked).mergeSort fun a b => decide (a.id ≤ b.id))
  pure linked

/-- Link the program: the loaded modules with their scopes, in the order they run. -/
def link (P : Program) : M W (List (Module × Env)) :=
  linkUsingScopes P fun frames => lift (P.scopes frames P.loaded)

end CoreJS

end
