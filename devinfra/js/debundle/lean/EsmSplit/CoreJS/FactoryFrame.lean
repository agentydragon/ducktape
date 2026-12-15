module

public import EsmSplit.CoreJS.LinkedPivotReads
public import EsmSplit.CoreJS.Scope

@[expose] public section

/-! A direct call of a reached ordinary closure can allocate in the caller's
region while storing callbacks whose captures reach other regions. -/

namespace CoreJS

variable {W : World}

private theorem local_forM {r R} {α : Type} (xs : List α) (step : α → M W PUnit)
    (localStep : ∀ x ∈ xs, Local r R (step x)) : Local r R (xs.forM step) := by
  induction xs with
  | nil => exact local_pure _
  | cons x xs ih =>
    exact (localStep x List.mem_cons_self).bind' fun _ =>
      ih fun y hy => localStep y (List.mem_cons_of_mem _ hy)

private theorem lookup_of_name (name : Name) :
    ∀ frame : List (Name × Addr), name ∈ frame.map (·.1) → ∃ a, frame.lookup name = some a
  | [], mem => by cases mem
  | (x, a) :: frame, mem => by
    by_cases same : x = name
    · subst x
      exact ⟨a, by simp [List.lookup]⟩
    · have later : name ∈ frame.map (·.1) := by simpa [same, Ne.symm same] using mem
      obtain ⟨b, found⟩ := lookup_of_name name frame later
      have different : (name == x) = false := by simp [Ne.symm same]
      exact ⟨b, by simpa only [List.lookup, different] using found⟩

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
    obtain ⟨b, lookup⟩ := lookup_of_name name frame inFrame
    have same : b = a := by
      simpa [entered, List.lookup_append, lookup, Option.or] using found
    exact same ▸ ((newCells_regions bindings allocates).1 _ (lookup_mem lookup)).trans region
  change Local r R ((funDecls body).forM (fun f => do
    initVar entered f.name (← makeFunc entered f)) >>= fun _ => pure entered : M W Env)
  refine (local_forM _ _ fun f mem => ?_).bind' fun _ => local_pure _
  exact (local_makeFunc entered f).bind' (local_initVar (localName _ (funDecl_name_lex (funDecl_of_mem mem))))

private theorem local_enterFactory {r R} {site : Option (Nat × Nat)} (name : DisplayName) (self : Bool)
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

private theorem local_factoryBody (r n : Nat) (env : Env) (body : List Stmt)
    (ok : factoryBody body = true) : Local r (fun _ => True) (execStmts n env body : M W Flow) := by
  induction n generalizing body with
  | zero => exact local_outOfFuel
  | succ n ih =>
    cases body with
    | nil => cases ok
    | cons s rest =>
      cases s with
      | funDecl f =>
        cases n with
        | zero => exact local_outOfFuel
        | succ n =>
          simpa only [execStmts, execStmt, continueBody, pure_bind] using ih rest ok
      | ret e =>
        cases rest with
        | cons s rest => cases ok
        | nil =>
          cases n with
          | zero => exact local_outOfFuel
          | succ n =>
            have eval := (allocOnly_local (W := W) r (fun _ => True) n).1 env e ok
              (fun _ _ _ _ => Or.inl trivial)
            change Local r (fun _ => True)
              (continueBody (.ret <$> evalExpr n env e) (execStmts (n + 1) env []) : M W Flow)
            have mapped : (Flow.ret <$> evalExpr n env e : M W Flow) =
                (evalExpr n env e >>= fun v => pure (.ret v)) := rfl
            rw [mapped]
            exact (eval.bind' fun v => local_pure (Flow.ret v)).bind' fun f => by
              cases f <;> exact local_pure _
      | _ => cases ok

/-- Once dispatch has found the ordinary closure, invoking this fragment
only replaces the caller's allocation region on a successful outcome. -/
theorem local_factory (r n : Nat) (name : DisplayName) (self : Bool)
    (params : List Name) (body : List Stmt) (closed : Env) (args : List Val)
    (ok : factoryBody body = true) (site : Option (Nat × Nat) := none) :
    Local r (fun _ => True)
      (runLocalCall (W := W) (callFn n) (execStmts n) (.mk name .normal self params body site) closed .undef args) := by
  change Local r (fun _ => True) (enterFunction (.mk name .normal self params body site) closed .undef args >>= fun env =>
    execStmts n env body >>= Flow.functionResult : M W Val)
  refine (local_enterFactory (site := site) _ _ _ _ _ _).bind' fun env =>
    (local_factoryBody r n env body ok).bind' fun flow => ?_
  cases flow <;> first | exact local_pure _ | exact local_unknown _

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

private theorem evalFactory (factory : FactoryBinding) (n : Nat) (env : Env) (name : Name)
    (args : List Expr) (allocates : allocOnlyAll args = true)
    (resolves : env.vars.lookup name = some factory.cell) {s : State W}
    (known : factory.Holds s) :
    evalExpr (n + 2) env (.call (.var name) args) s =
      (evalArgs (n + 1) env args >>= fun vs =>
        runLocalCall (callFn n) (execStmts n) (.mk factory.name .normal factory.self factory.params factory.body factory.site)
          factory.closed .undef vs) s := by
  obtain ⟨bound, o, atObj, ordinary, code⟩ := known
  have read : readVar env name s = .ok (.obj factory.addr) s := by
    simp only [readVar, resolves, M.bind_apply, getState, bound]
    rfl
  simp only [evalExpr, directExprCall, M.bind_apply, read]
  have keeps := (allocOnly_keeps (W := W) (n + 1)).2.1 env args s s allocates (Extends.refl s)
  cases evaluated : evalArgs (n + 1) env args s with
  | ok vs mid =>
    rw [evaluated] at keeps
    have get : getNonProxyObj factory.addr mid = .ok o mid := by
      simp [getNonProxyObj, keeps.objs _ _ atObj, ordinary]
    simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, pure,
      keeps.objs _ _ atObj, Option.bind_some, ordinary, pure_bind, get, M.bind_apply, code]
    rfl
  | _ => rfl

/-- Executing the reached factory initializer has the result of a local
computation. This uses the actual callee and argument evaluation in the
original declaration, including its original fuel and binding write. -/
theorem factoryInitializerLocal {factory : FactoryBinding} {n id : Nat}
    {env : Env} {x name : Name} {kind : DeclKind} {args : List Expr}
    {s t : State W} {flow : Flow}
    (known : factory.Holds s) (allocates : allocOnlyAll args = true)
    (resolves : env.vars.lookup name = some factory.cell)
    (dest : ∀ c, env.vars.lookup x = some c → c.region = id + 1)
    (run : runUnit n env id (.decl kind x (.call (.var name) args)) s = .ok flow t) :
    ∃ action : M W Flow, Local (id + 1) (fun _ => True) action ∧ inRegion id action s = .ok flow t := by
  obtain ⟨mid, step, rfl⟩ := runUnit_ok run
  cases n with
  | zero => cases step
  | succ n =>
    cases n with
    | zero => cases kind <;> cases step
    | succ n =>
      cases n with
      | zero => cases kind <;> cases step
      | succ n =>
        let action : M W Flow :=
          (evalArgs (n + 1) env args >>= fun vs =>
            runLocalCall (callFn n) (execStmts n) (.mk factory.name .normal factory.self factory.params factory.body factory.site)
              factory.closed .undef vs) >>= fun v =>
          (if kind = .var then writeVar env x v else initVar env x v) >>= fun _ => pure .normal
        have same := evalFactory factory n env name args allocates resolves
          (s := { s with region := id + 1 }) known
        refine ⟨action, ?_, inRegion_of ?_⟩
        · unfold action
          refine (((allocOnly_local (W := W) (id + 1) (fun _ => True) (n + 1)).2.1 env args
            allocates (fun _ _ _ _ => Or.inl trivial)).bind' fun vs =>
              local_factory _ _ _ _ _ _ _ vs factory.allocating factory.site).bind' fun v => ?_
          have init : Local (id + 1) (fun _ => True)
              (if kind = .var then writeVar env x v else initVar env x v : M W Unit) := by
            split
            · exact local_writeVar dest v
            · exact local_initVar dest v
          exact init.bind' fun _ => local_pure _
        · cases kind <;> simpa only [execStmt, M.bind_apply, same, action, reduceCtorEq, ↓reduceIte] using step

end CoreJS
