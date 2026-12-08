module

public import EsmSplit.CoreJS.LinkedBehavior
public import EsmSplit.CoreJS.Move
public import EsmSplit.CoreJS.Reachability
public import EsmSplit.CoreJS.Split

@[expose] public section

namespace CoreJS

private theorem sameUnits_refl : ∀ units : List CoreJS.LinkedUnit, CoreJS.SameUnits units units
  | [] => .nil
  | (_, stmt, env) :: rest =>
    .cons ⟨rfl, rfl, CoreJS.Agree.refl stmt.free env⟩ (sameUnits_refl rest)

/-- Renaming an import-free singleton module or changing its export table leaves
its execution unchanged. Its original body identities determine allocation. -/
theorem runProgram_singleModuleMetadata (body : List (Nat × CoreJS.Stmt))
    (hbody : body.Pairwise fun a b => a.1 ≤ b.1) (name : String) (exports : List (String × String))
    (W : CoreJS.World) (fuel : Nat) :
    CoreJS.runProgram W display fuel
        ({ entry := name, modules := [{ name, imports := [], body, exports }] } : CoreJS.Program) =
      CoreJS.runProgram W display fuel
        ({ entry := "main", modules := [{ name := "main", imports := [], body, exports := [] }] } :
          CoreJS.Program) := by
  let sourceModule : CoreJS.Module := { name, imports := [], body, exports }
  let targetModule : CoreJS.Module := { name := "main", imports := [], body, exports := [] }
  let source : CoreJS.Program := { entry := name, modules := [sourceModule] }
  let target : CoreJS.Program := { entry := "main", modules := [targetModule] }
  change CoreJS.runProgram W display fuel source = CoreJS.runProgram W display fuel target
  have sourceLoaded : source.loaded = [sourceModule] := by
    simp [CoreJS.Program.loaded, CoreJS.Program.evalOrder, CoreJS.Program.visit,
      EsmSplit.visitImports, CoreJS.Program.find, source, sourceModule]
  have targetLoaded : target.loaded = [targetModule] := by
    simp [CoreJS.Program.loaded, CoreJS.Program.evalOrder, CoreJS.Program.visit,
      EsmSplit.visitImports, CoreJS.Program.find, target, targetModule]
  have hregions : source.regions = target.regions := by
    simp [CoreJS.Program.regions, source, target, sourceModule, targetModule]
  have htops : source.tops = target.tops := by
    simp [CoreJS.Program.tops, CoreJS.Program.loaded, CoreJS.Program.evalOrder,
      CoreJS.Program.visit, EsmSplit.visitImports, CoreJS.Program.find, source, target,
      sourceModule, targetModule]
  have hscopes : CoreJS.ScopesAgree source target := by
    intro frames _
    let env : CoreJS.Env := { vars := sourceModule.scope frames, this := .undef }
    have envEq : env = { vars := targetModule.scope frames, this := .undef } := by
      simp [env, sourceModule, targetModule, CoreJS.Module.scope]
    refine ⟨[(sourceModule, env)], [(targetModule, env)], ?_, ?_, ?_, ?_⟩
    · rw [sourceLoaded]
      simp [CoreJS.Program.scopes, CoreJS.Program.imported, sourceModule, env] <;> rfl
    · rw [targetLoaded]
      simp [CoreJS.Program.scopes, CoreJS.Program.imported, targetModule, env, envEq] <;> rfl
    · simp only [CoreJS.unitsOf, List.flatMap_cons, List.flatMap_nil, List.append_nil]
      change
        CoreJS.SameUnits (sourceModule.body.map fun (id, stmt) => (id, stmt, env))
          (targetModule.body.map fun (id, stmt) => (id, stmt, env))
      rw [show targetModule.body = sourceModule.body by rfl]
      exact sameUnits_refl _
    · simp only [CoreJS.unitsOf, List.flatMap_cons, List.flatMap_nil, List.append_nil]
      change
        (sourceModule.body.map fun (id, stmt) => (id, stmt, env)).Pairwise
          fun a b : CoreJS.LinkedUnit => a.1 ≤ b.1
      exact
        (List.pairwise_map (f := fun p : Nat × CoreJS.Stmt => (p.1, p.2, env)) (R :=
              fun a b : CoreJS.LinkedUnit => a.1 ≤ b.1)).2
          hbody
  exact CoreJS.run_same hregions htops hscopes fuel

/-- A reached lexical initializer writes the value returned by its actual
evaluation. Effects of evaluation remain in the returned state. -/
theorem execute_lexical {W : World} (fuel : Nat) (env : Env) (kind : DeclKind)
    (lexical : kind = .let_ ∨ kind = .const) (name : Name) (expr : Expr) (addr : Addr)
    (lookup : env.vars.lookup name = some addr) (s t : State W) (value : Val)
    (evaluated : evalExpr fuel env expr s = .ok value t) :
    execStmt (fuel + 1) env (.decl kind name expr) s = .ok .normal (t.assign addr value) := by
  rcases lexical with letKind | constKind <;> subst kind <;>
    simp only [execStmt, M.bind_apply, evaluated, initVar, lookup] <;>
    rfl

/-- If the reached cell exists after evaluation, it is initialized with the
actual value, retains mutability, and no other cell is changed by the write. -/
theorem execute_lexical_initialized {W : World} (fuel : Nat) (env : Env) (kind : DeclKind)
    (lexical : kind = .let_ ∨ kind = .const) (name : Name) (expr : Expr) (addr : Addr)
    (lookup : env.vars.lookup name = some addr) (s t : State W) (value : Val) (binding : Binding)
    (evaluated : evalExpr fuel env expr s = .ok value t) (present : t.cellAt addr = some binding) :
    execStmt (fuel + 1) env (.decl kind name expr) s = .ok .normal (t.assign addr value) ∧
      (t.assign addr value).cellAt addr = some { binding with value := some value } ∧
      ∀ other, other ≠ addr → (t.assign addr value).cellAt other = t.cellAt other := by
  refine ⟨execute_lexical fuel env kind lexical name expr addr lookup s t value evaluated, ?_, ?_⟩
  · simp [State.cellAt_assign_self, present]
  · intro other different
    exact State.cellAt_assign_other t addr value other different

private theorem newCells_ok {W : World} (bindings : List (Name × Binding)) (s : State W)
    (inside : s.region < s.cells.size) :
    ∃ frame ready, newCells bindings s = .ok frame ready ∧ ready.cells.size = s.cells.size := by
  induction bindings generalizing s with
  | nil => exact ⟨[], s, rfl, rfl⟩
  | cons pair rest ih =>
    obtain ⟨name, binding⟩ := pair
    let cells := s.cells[s.region]'inside
    let next : State W := { s with cells := s.cells.set! s.region (cells.push binding) }
    have size : next.cells.size = s.cells.size := by simp [next, Array.set!]
    let address : Addr := ⟨s.region, cells.size⟩
    have head : newCell binding s = .ok address next := by
      simp [newCell, Array.getElem?_eq_getElem inside, cells, address, next]
    have insideNext : next.region < next.cells.size := by
      rw [size]
      exact inside
    obtain ⟨frame, ready, tail, readySize⟩ := ih next insideNext
    refine ⟨(name, address) :: frame, ready, ?_, readySize.trans size⟩
    rw [newCells, M.bind_apply, head]
    change (newCells rest >>= fun frame => pure ((name, address) :: frame)) next = _
    rw [M.bind_apply, tail] <;> rfl

/-- Top-level allocation succeeds whenever all statement regions exist.
The binding list may be empty or contain multiple bindings. -/
theorem declareTops_ok {W : World} (tops : List (Nat × Stmt)) (s : State W)
    (regions : ∀ p ∈ tops, p.1 + 1 < s.cells.size) :
    ∃ frames ready, declareTops tops s = .ok frames ready ∧ ready.cells.size = s.cells.size := by
  induction tops generalizing s with
  | nil => exact ⟨[], s, rfl, rfl⟩
  | cons p rest ih =>
    obtain ⟨id, stmt⟩ := p
    let start : State W := { s with region := id + 1 }
    obtain ⟨frame, allocated, head, allocatedSize⟩ :=
      newCells_ok stmt.bindings start (regions (id, stmt) (by simp))
    let next : State W := { allocated with region := 0 }
    have size : next.cells.size = s.cells.size := allocatedSize
    have region : inRegion id (newCells stmt.bindings) s = .ok frame next := inRegion_of head
    obtain ⟨frames, ready, tail, readySize⟩ :=
      ih next (fun p hp => size.symm ▸ regions p (List.mem_cons_of_mem _ hp))
    refine ⟨(id, frame) :: frames, ready, ?_, readySize.trans size⟩
    rw [declareTops, M.bind_apply, region]
    change (declareTops rest >>= fun frames => pure ((id, frame) :: frames)) next = _
    rw [M.bind_apply, tail] <;> rfl

/-- Declaration allocation uses the general top-level region bound. -/
theorem declareDeclTops_ok {W : World} (tops : List (Nat × Stmt))
    (_decls : ∀ p ∈ tops, ∃ kind name value, p.2 = .decl kind name value) (s : State W)
    (regions : ∀ p ∈ tops, p.1 + 1 < s.cells.size) :
    ∃ frames ready, declareTops tops s = .ok frames ready ∧ ready.cells.size = s.cells.size :=
  declareTops_ok tops s regions

/-- The const-only case uses the same declaration allocation proof. -/
theorem declareConstTops_ok {W : World} (tops : List (Nat × Stmt))
    (consts : ∀ p ∈ tops, ∃ name value, p.2 = .decl .const name value) (s : State W)
    (regions : ∀ p ∈ tops, p.1 + 1 < s.cells.size) :
    ∃ frames ready, declareTops tops s = .ok frames ready ∧ ready.cells.size = s.cells.size := by
  apply declareDeclTops_ok tops _ s regions
  intro p hp
  obtain ⟨name, value, shape⟩ := consts p hp
  exact ⟨.const, name, value, shape⟩

/-- Whether the modeled linker leaves this statement for execution without
installing any function value at link time. -/
def Stmt.unhoisted : Stmt → Bool
  | .funDecl _ => false
  | .opaque _ _ funs _ _ => funs.isEmpty
  | _ => true

theorem initFunctions_unhoisted {W : World} (units : List LinkedUnit)
    (unhoisted : ∀ u ∈ units, u.stmt.unhoisted = true) :
    (initFunctions units : M W Unit) = pure () := by
  induction units with
  | nil => rfl
  | cons u rest ih =>
    obtain ⟨id, stmt, env⟩ := u
    have row := unhoisted (id, stmt, env) List.mem_cons_self
    have head : (initFunction (id, stmt, env) : M W Unit) = pure () := by
      change stmt.unhoisted = true at row
      cases stmt with
      | «opaque» _ _ funs _ _ => cases funs <;> simp_all [Stmt.unhoisted, initFunction]
      | _ => simp_all [Stmt.unhoisted, initFunction]
    simp only [initFunctions, head, pure_bind,
      ih (fun u hu => unhoisted u (List.mem_cons_of_mem _ hu))]

theorem initFunctions_declarations {W : World} (units : List LinkedUnit)
    (decls : ∀ u ∈ units, ∃ kind name value, u.stmt = .decl kind name value) :
    (initFunctions units : M W Unit) = pure () := by
  apply initFunctions_unhoisted
  intro u member
  obtain ⟨kind, name, value, shape⟩ := decls u member
  simp [shape, Stmt.unhoisted]

private theorem initFunctions_const {W : World} (units : List LinkedUnit)
    (consts : ∀ u ∈ units, ∃ name value, u.stmt = .decl .const name value) :
    (initFunctions units : M W Unit) = pure () := by
  apply initFunctions_declarations units
  intro u member
  obtain ⟨name, value, shape⟩ := consts u member
  exact ⟨.const, name, value, shape⟩

/-- Link the original singleton declaration module with its explicit public/local
export table. Its actual allocation frames are available to compare entry lookups
and to construct the linked scopes of an order-preserving plan. Const initializers
are only evaluated after linking. -/
theorem link_singleModuleConst (name : Name) (exports : List (Name × Name)) (ss : List Stmt)
    (consts : ∀ s ∈ ss, ∃ x value, s = .decl .const x value) (w : World) (display : Display) :
    let m : Module := ⟨name, [], (List.range ss.length).zip ss, exports⟩
    let source : Program := ⟨name, [m]⟩
    ∃ (frames : List (Nat × List (Name × Addr))) (before : LinkedBehavior.CheckedLink source w display),
      declareTops m.body (initialState w source.regions display) = .ok frames before.ready ∧
        FramesOf m.body frames ∧ before.linked = [(m, bundleEnv ss frames)] := by
  let m : Module := ⟨name, [], (List.range ss.length).zip ss, exports⟩
  let source : Program := ⟨name, [m]⟩
  change
    ∃ (frames : List (Nat × List (Name × Addr))) (before : LinkedBehavior.CheckedLink source w display),
      declareTops m.body (initialState w source.regions display) = .ok frames before.ready ∧
        FramesOf m.body frames ∧ before.linked = [(m, bundleEnv ss frames)]
  have loaded : source.loaded = [m] := by
    simp [Program.loaded, Program.evalOrder, Program.visit, EsmSplit.visitImports, Program.find,
      source, m]
  have tops : source.tops = m.body := by simp [Program.tops, loaded, m, mergeSort_zip_range]
  have regions : source.regions = ss.length := single_regions ss
  have bounds : ∀ p ∈ m.body, p.1 + 1 < (initialState w source.regions display).cells.size := by
    intro p hp
    have ordinal := List.mem_range.1 (List.of_mem_zip hp).1
    simpa [initialState, regions] using Nat.succ_lt_succ ordinal
  obtain ⟨frames, ready, allocated, _⟩ :=
    declareConstTops_ok m.body (fun p hp => consts p.2 (List.of_mem_zip hp).2)
      (initialState w source.regions display) bounds
  let env := bundleEnv ss frames
  have scopes : source.scopes frames source.loaded = .ok [(m, env)] := by rw [loaded] <;> rfl
  have identities : (checkIdentities m.body : M w Unit) = pure () := by
    change checkIdentities ((List.range ss.length).zip ss) = _
    rw [checkIdentities, List.map_fst_zip (by simp)]
    simp [List.nodup_range]
  have sorted : (unitsOf [(m, env)]).Pairwise fun a b => a.id ≤ b.id := by
    change
      (((List.range ss.length).zip ss).map (fun p : Nat × Stmt => (p.1, p.2, env)) ++ []).Pairwise
        (fun a b : LinkedUnit => a.id ≤ b.id)
    rw [List.append_nil, List.pairwise_map]
    exact zip_range_sorted ss
  have hoists : (initFunctions (unitsOf [(m, env)]) : M w Unit) = pure () := by
    apply initFunctions_const
    intro u hu
    simp only [unitsOf, List.flatMap_cons, List.flatMap_nil, List.append_nil, m] at hu
    obtain ⟨⟨id, s⟩, hs, rfl⟩ := List.mem_map.1 hu
    exact consts s (List.of_mem_zip hs).2
  have equation : link source (initialState w source.regions display) = .ok [(m, env)] ready := by
    unfold link linkUsingScopes
    rw [tops, identities, pure_bind, M.bind_apply, allocated]
    change
      (lift (source.scopes frames source.loaded) >>= fun linked => do
            initFunctions ((unitsOf linked).mergeSort fun a b => decide (a.id ≤ b.id))
            pure linked)
          ready =
        _
    rw [scopes, lift, pure_bind, sorted_units sorted, hoists, pure_bind] <;> rfl
  exact ⟨frames, ⟨[(m, env)], ready, equation⟩, allocated, declareTops_names _ allocated, rfl⟩

end CoreJS

end
