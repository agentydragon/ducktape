module

public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.KeyLookup
public import EsmSplit.CoreJS.LinkAllocation
public import EsmSplit.CoreJS.ScopeKernel

@[expose] public section

/-! A reached factory closes over the scope saved in its heap object.
Entering it allocates parameters and hoisted bindings in the caller's region.
Nothing here executes the body. -/

namespace CoreJS

variable {W : World}

private theorem local_forM {r R} {α : Type} (xs : List α) (step : α → M W PUnit)
    (localStep : ∀ x ∈ xs, Local r R (step x)) : Local r R (xs.forM step) := by
  induction xs with
  | nil => exact local_pure _
  | cons x xs ih =>
    exact (localStep x List.mem_cons_self).bind' fun _ =>
      ih fun y hy => localStep y (List.mem_cons_of_mem _ hy)

private theorem local_enterBlock {r R} (env : Env) (body : List Stmt) :
    Local r R (enterBlock env body : M W Env) := by
  unfold enterBlock declare
  simp only [bind_assoc, pure_bind]
  let bindings := (lexDecls body).map fun (x, mutable) => (x, ({ value := none, mutable } : Binding))
  refine (local_newCells bindings).bind fun frame ⟨s, t, region, allocates⟩ => ?_
  let entered := { env with vars := frame ++ env.vars }
  have localName (name : Name) (mem : name ∈ lexNames body) (a : Addr)
      (found : entered.vars.lookup name = some a) : a.region = r := by
    have inFrame : name ∈ frame.map (·.1) := by
      rw [newCells_names bindings allocates, lexBindings_names]
      exact mem
    have present : frame.lookup name ≠ none := fun h => lookup_none_iff_not_mem_keys.mp h inFrame
    obtain ⟨b, lookup⟩ := Option.ne_none_iff_exists'.mp present
    have same : b = a := by
      simpa [entered, List.lookup_append, lookup, Option.or] using found
    exact same ▸ ((newCells_regions bindings allocates).1 _ (lookup_mem lookup)).trans region
  change Local r R ((funDecls body).forM (fun f => do
    initVar entered f.name (← makeFunc entered f)) >>= fun _ => pure entered : M W Env)
  refine (local_forM _ _ fun f mem => ?_).bind' fun _ => local_pure _
  exact (local_makeFunc entered f).bind' (local_initVar (localName _ (funDecl_name_lex (funDecl_of_mem mem))))

theorem local_enterFactory {r R} {site : Option (Nat × Nat)} (name : DisplayName) (self : Bool)
    (params : List Name) (body : List Stmt) (closed : Env) (args : List Val) :
    Local r R (enterFunction (.mk name .normal self params body site) closed .undef args : M W Env) := by
  unfold enterFunction strictArgumentsBindings
  have implicit : Local r R
      ((if !FuncKind.normal.isArrow && (freeStmts body).contains "arguments" then do
        let a ← alloc (strictArgumentsObject args)
        pure [("arguments", { value := some (.obj a), mutable := true : Binding })]
      else pure []) : M W (List (Name × Binding))) := by
    split
    · exact (local_alloc _).bind' fun _ => local_pure _
    · exact local_pure _
  refine implicit.bind' fun supplied => ?_
  change Local r R
    ((pure (fixedParameterBindings params args) >>= fun ps =>
      declare { closed with this := .undef }
        (((ps ++ ((varNamesOf body).eraseDups.filter (!params.contains ·)).map
          fun x => (x, ({ value := some .undef, mutable := true } : Binding))) ++ supplied) ++
          newTargetBindings (.mk name .normal self params body site) .undef) >>= fun env =>
        enterBlock env body) : M W Env)
  exact (local_pure _).bind' fun _ => (local_declare _ _).bind' fun _ => local_enterBlock _ _

/-- Hoisted declarations and an allocation-only return expression. The
bodies of hoisted or returned functions are evaluated only on a later call. -/
def factoryBody : List Stmt → Bool
  | [.ret e] => e.allocOnly
  | .funDecl _ :: rest => factoryBody rest
  | _ => false

/-- A resolved variable and the ordinary closure stored in the linked heap. -/
structure FactoryBinding where
  cell : Addr
  addr : Addr
  name : DisplayName
  self : Bool
  params : List Name
  body : List Stmt
  site : Option (Nat × Nat)
  closed : Env
  fields : List (PropertyKey × Expr)
  mutable : Bool
  allocating : factoryBody body = true

def FactoryBinding.Holds (factory : FactoryBinding) (s : State W) : Prop :=
  s.cellAt factory.cell = some ⟨some (.obj factory.addr), factory.mutable⟩ ∧
    ∃ o, s.objAt factory.addr = some o ∧ o.proxy = none ∧ o.code =
      some (.closure (.mk factory.name .normal factory.self factory.params factory.body factory.site)
        factory.closed factory.fields)

/-- Read the live descriptor in the linked heap. The caller still needs to
establish that it remains the reached descriptor after earlier steps. -/
def FactoryBinding.atCell? (s : State W) (cell : Addr) :
    Option ((factory : FactoryBinding) ×' PLift (factory.cell = cell ∧ factory.Holds s)) := do
  match bound : s.cellAt cell with
  | some ⟨some (.obj addr), mutable⟩ =>
    match atObj : s.objAt addr with
    | some obj =>
      match code : obj.code with
      | some (.closure (.mk name .normal self params body site) closed fields) =>
        if ok : factoryBody body = true ∧ obj.proxy = none then
          return ⟨⟨cell, addr, name, self, params, body, site, closed, fields, mutable, ok.1⟩,
            ⟨rfl, bound, obj, atObj, ok.2, code⟩⟩
        else none
      | _ => none
    | none => none
  | _ => none

theorem FactoryBinding.transfer (factory : FactoryBinding) {s t : State W}
    (known : factory.Holds s)
    (cellRow : t.cells[factory.cell.region]? = s.cells[factory.cell.region]?)
    (heapRow : t.heap[factory.addr.region]? = s.heap[factory.addr.region]?) : factory.Holds t := by
  obtain ⟨bound, o, atObj, ordinary, code⟩ := known
  exact ⟨by simpa only [State.cellAt, cellRow] using bound, o,
    by simpa only [State.objAt, heapRow] using atObj, ordinary, code⟩

/-- Pick a linked factory used with an argument that captures the watched
record. The subsequent prefix proof checks every intervening unit. -/
def FactoryBinding.forReceiver? (ready : State World.probe) (units : List LinkedUnit)
    (pivot : Nat) (receiver : Addr) :
    Option ((f : FactoryBinding) ×' PLift (f.Holds ready)) :=
  (units.takeWhile (·.id != pivot)).findSome? fun u => do
    let .decl _ _ (.call (.var name) args) := u.stmt | none
    guard (allocOnlyAll args && (freeExprs args).any (fun x => u.env.vars.lookup x == some receiver))
    let cell ← u.env.vars.lookup name
    let ⟨factory, ⟨_, atLink⟩⟩ ← FactoryBinding.atCell? ready cell
    guard (factory.cell.region != 0 && factory.addr.region != 0)
    return ⟨factory, ⟨atLink⟩⟩

namespace PrefixProjection

def FactoryAt (factory : Option FactoryBinding) (s : State w) : Prop :=
  match factory with
  | none => True
  | some f => f.Holds s

def FactoryAway (factory : Option FactoryBinding) (r : Nat) : Prop :=
  match factory with
  | none => True
  | some f => f.cell.region ≠ r ∧ f.addr.region ≠ r

instance (factory : Option FactoryBinding) (r : Nat) : Decidable (FactoryAway factory r) := by
  cases factory <;> unfold FactoryAway <;> infer_instance

/-- The factory stays live across a local allocation only when the write
misses both the descriptor cell and the heap row holding the closure. -/
theorem FactoryAt.transferExcept {factory : Option FactoryBinding} {r : Nat} {s t : State w}
    (known : FactoryAt factory s) (away : FactoryAway factory r)
    (rows : ∀ q, q ≠ r → t.heap[q]? = s.heap[q]? ∧ t.cells[q]? = s.cells[q]?) : FactoryAt factory t := by
  cases factory with
  | none => trivial
  | some f => exact f.transfer known (rows _ away.1).2 (rows _ away.2).1

end PrefixProjection

end CoreJS

end
