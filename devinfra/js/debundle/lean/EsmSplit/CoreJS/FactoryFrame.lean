module

public import EsmSplit.CoreJS.FactoryScope
public import EsmSplit.CoreJS.MoveLocal

@[expose] public section

/-! A direct call of a reached ordinary closure can allocate in the caller's
region while storing callbacks whose captures reach other regions. -/

namespace CoreJS

variable {W : World}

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
    exact callFn_local (keeps.objs _ _ atObj) ordinary code rfl rfl n .undef vs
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
